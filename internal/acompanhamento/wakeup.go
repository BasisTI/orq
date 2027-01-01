package acompanhamento

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/refs"
)

// ArquivoWakeupEntregues guarda, no diretório de estado, os avisos de entrega já enviados ao
// Herdr cuja confirmação na Central ainda não concluiu (evita duplicata após reinício).
const ArquivoWakeupEntregues = "wakeup-entregues.json"

type reciboWakeup struct {
	Emissor string                    `json:"emissor"`
	Chave   central.ChaveAvisoEntrega `json:"chave"`
}

type entregaPendenteWakeup struct {
	ondaID int64
	chave  central.ChaveAvisoEntrega
	resumo string
}

// Despertador consolida no daemon o wakeup confiável do coordenador via `herdr agent prompt`
// quando entregas de workers chegam (US #186), usando a reconciliação de entregas (#168),
// reserva exclusiva durável na Central (`aviso_entrega`), recibo atômico local e retry/backoff
// para corrida `working` e falhas transitórias.
type Despertador struct {
	St          api.Central
	Av          pendencias.Avisador
	DirEstado   string
	Emissor     string
	BackoffBase time.Duration
	BackoffMax  time.Duration
	Now         func() time.Time
	Log         func(format string, args ...any)

	backoff  *pendencias.BackoffDestino
	semMarca map[string]reciboWakeup
	lido     bool
}

func (d *Despertador) idEmissor() string {
	if strings.TrimSpace(d.Emissor) != "" {
		return strings.TrimSpace(d.Emissor)
	}
	return fmt.Sprintf("daemon-wakeup-%d", os.Getpid())
}

func (d *Despertador) obterBackoff() *pendencias.BackoffDestino {
	if d.BackoffBase <= 0 {
		return nil
	}
	if d.backoff == nil {
		maxDur := d.BackoffMax
		if maxDur <= 0 {
			maxDur = 30 * time.Second
		}
		d.backoff = &pendencias.BackoffDestino{Base: d.BackoffBase, Max: maxDur, Now: d.Now}
	}
	return d.backoff
}

func (d *Despertador) logf(f string, a ...any) {
	if d.Log != nil {
		d.Log(f, a...)
	}
}

func (d *Despertador) carregar() {
	if d.lido {
		return
	}
	d.lido = true
	if d.semMarca == nil {
		d.semMarca = map[string]reciboWakeup{}
	}
	if d.DirEstado == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(d.DirEstado, ArquivoWakeupEntregues))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		d.logf("%s ilegível, um wakeup entregue pode se repetir: %v", ArquivoWakeupEntregues, err)
		return
	}
	var lista []reciboWakeup
	if err := json.Unmarshal(b, &lista); err == nil {
		carregou := false
		for _, rec := range lista {
			if rec.Chave.Chave != "" {
				d.semMarca[rec.Chave.Chave] = rec
				carregou = true
			}
		}
		if carregou || len(lista) == 0 {
			return
		}
	}
	// Compatibilidade com recibos gravados sem o campo emissor.
	var legado []central.ChaveAvisoEntrega
	if err := json.Unmarshal(b, &legado); err != nil {
		d.logf("%s ilegível, um wakeup entregue pode se repetir: %v", ArquivoWakeupEntregues, err)
		return
	}
	for _, it := range legado {
		if it.Chave != "" {
			d.semMarca[it.Chave] = reciboWakeup{Chave: it}
		}
	}
}

func (d *Despertador) guardar() {
	if d.DirEstado == "" {
		return
	}
	chaves := make([]string, 0, len(d.semMarca))
	for k := range d.semMarca {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	lista := make([]reciboWakeup, 0, len(chaves))
	for _, k := range chaves {
		lista = append(lista, d.semMarca[k])
	}
	b, err := json.Marshal(lista)
	if err == nil {
		destino := filepath.Join(d.DirEstado, ArquivoWakeupEntregues)
		if err = os.WriteFile(destino+".tmp", b, 0o600); err == nil {
			err = os.Rename(destino+".tmp", destino)
		}
	}
	if err != nil {
		d.logf("não gravei %s: %v", ArquivoWakeupEntregues, err)
	}
}

func (d *Despertador) reconciliarTodasEntregasOnda(ctx context.Context, coord string, ondaID int64) ([]central.EntregaOnda, error) {
	p := central.PedidoEntregas{Coordenador: coord, OndaID: ondaID, Limite: 100}
	var todas []central.EntregaOnda
	for {
		pagina, err := d.St.ReconciliarEntregasOnda(ctx, p)
		if err != nil {
			return nil, err
		}
		todas = append(todas, pagina.Entregas...)
		if pagina.Proxima == 0 {
			break
		}
		if pagina.Proxima <= p.Desde {
			return nil, fmt.Errorf("paginação de entregas não avançou (desde=%d proxima=%d)", p.Desde, pagina.Proxima)
		}
		p.Desde, p.Marco, p.Historia = pagina.Proxima, pagina.Marco, pagina.Historia
	}
	return todas, nil
}

// avisoJaConcluido verifica na Central se a chave já está em status terminal entregue/consumida.
func (d *Despertador) avisoJaConcluido(ctx context.Context, it central.ChaveAvisoEntrega) (bool, error) {
	u := refs.US{Projeto: it.Projeto, Ref: it.Ref}
	lista, err := d.St.ListarAvisosEntrega(ctx, &u, "")
	if err != nil {
		return false, err
	}
	for _, a := range lista {
		if a.Chave == it.Chave {
			return a.Status == central.StatusAvisoEntregue || a.Status == central.StatusAvisoConsumida, nil
		}
	}
	return false, nil
}

// Ciclo verifica entregas pendentes nas ondas abertas próprias da máquina e acorda os
// coordenadores elegíveis (idle/done) com um único prompt consolidado por coordenador.
func (d *Despertador) Ciclo(ctx context.Context) error {
	if d == nil || d.St == nil || d.Av == nil {
		return nil
	}
	d.carregar()
	emissor := d.idEmissor()
	var primeiroErro error

	// 1. Conclui confirmações pendentes de wakeups já entregues antes de um reinício ou queda
	// da Central (nunca reenvia o prompt), preservando o emissor original da reserva.
	if len(d.semMarca) > 0 {
		chaves := make([]string, 0, len(d.semMarca))
		for k := range d.semMarca {
			chaves = append(chaves, k)
		}
		sort.Strings(chaves)
		mudou := false
		for _, k := range chaves {
			if ctx.Err() != nil {
				break
			}
			rec := d.semMarca[k]
			emOrig := strings.TrimSpace(rec.Emissor)
			if emOrig == "" {
				emOrig = emissor
			}
			errConf := d.St.ConfirmarEntregaAvisos(ctx, emOrig, []central.ChaveAvisoEntrega{rec.Chave}, central.StatusAvisoEntregue, "")
			if errConf != nil {
				cod := output.AsError(errConf).Code
				if cod == "reserva_inexistente" || cod == "reserva_nao_ativa" {
					concluido, errList := d.avisoJaConcluido(ctx, rec.Chave)
					if errList != nil {
						if primeiroErro == nil {
							primeiroErro = errList
						}
						continue
					}
					if concluido {
						errConf = nil
					} else {
						res, errRes := d.St.ReservarAvisos(ctx, emissor, []central.ChaveAvisoEntrega{rec.Chave})
						if errRes != nil {
							if primeiroErro == nil {
								primeiroErro = errRes
							}
							continue
						}
						if len(res) > 0 {
							if errC2 := d.St.ConfirmarEntregaAvisos(ctx, emissor, res, central.StatusAvisoEntregue, ""); errC2 != nil {
								if primeiroErro == nil {
									primeiroErro = errC2
								}
								continue
							}
							errConf = nil
						}
					}
				}
			}
			if errConf != nil {
				if primeiroErro == nil {
					primeiroErro = errConf
				}
				continue
			}
			delete(d.semMarca, k)
			mudou = true
		}
		if mudou {
			d.guardar()
		}
	}

	snap, err := d.St.SnapshotProprio(ctx, false)
	if err != nil {
		if primeiroErro == nil {
			primeiroErro = err
		}
		return primeiroErro
	}

	bo := d.obterBackoff()
	for _, coord := range snap.Coordenadores {
		if ctx.Err() != nil {
			break
		}
		pane := ""
		if coord.PaneID != nil {
			pane = strings.TrimSpace(*coord.PaneID)
		}
		if pane == "" {
			continue
		}
		if bo != nil && !bo.PodeTentar(coord.Nome) {
			continue
		}

		var pendentes []entregaPendenteWakeup
		for _, o := range coord.Ondas {
			if o.EncerradaEm != nil || o.PausadaEm != nil {
				continue
			}
			entregas, errQ := d.reconciliarTodasEntregasOnda(ctx, coord.Nome, o.ID)
			if errQ != nil {
				if primeiroErro == nil {
					primeiroErro = errQ
				}
				continue
			}
			for _, e := range entregas {
				if e.Seq <= 0 {
					continue
				}
				if e.Situacao != "pendente_avaliacao" && e.Situacao != "incerta_conferencia" {
					continue
				}
				u, errU := refs.ParseUS(e.US)
				if errU != nil || u.Projeto == "" {
					continue
				}
				papel := e.Papel
				if papel == "" {
					papel = "worker"
				}
				chave := fmt.Sprintf("aviso:%s:%s:%s:c%d:r%d:%s:s%d", coord.Nome, central.TipoEfeitoResumoMudanca, u.Chave(), e.Ciclo, e.Rodada, papel, e.Seq)
				if _, jaEntregue := d.semMarca[chave]; jaEntregue {
					continue
				}
				it := central.ChaveAvisoEntrega{
					Chave:       chave,
					OndaID:      o.ID,
					Projeto:     u.Projeto,
					Ref:         u.Ref,
					Coordenador: coord.Nome,
					TipoEfeito:  central.TipoEfeitoResumoMudanca,
					Referencia:  fmt.Sprintf("%s:c%d:r%d:%s", u.Chave(), e.Ciclo, e.Rodada, papel),
					Versao:      int(e.Seq),
				}
				pendentes = append(pendentes, entregaPendenteWakeup{
					ondaID: o.ID,
					chave:  it,
					resumo: fmt.Sprintf("onda #%d %s r%d %s (%s)", o.ID, u.Chave(), e.Rodada, papel, e.Situacao),
				})
			}
		}

		if len(pendentes) == 0 {
			continue
		}

		pedidos := make([]central.ChaveAvisoEntrega, len(pendentes))
		porChave := make(map[string]entregaPendenteWakeup, len(pendentes))
		for i, p := range pendentes {
			pedidos[i] = p.chave
			porChave[p.chave.Chave] = p
		}

		reservadas, errRes := d.St.ReservarAvisos(ctx, emissor, pedidos)
		if errRes != nil {
			if primeiroErro == nil {
				primeiroErro = errRes
			}
			continue
		}
		if len(reservadas) == 0 {
			continue
		}

		enviar := make([]entregaPendenteWakeup, 0, len(reservadas))
		for _, r := range reservadas {
			if p, ok := porChave[r.Chave]; ok {
				enviar = append(enviar, p)
			}
		}
		if len(enviar) == 0 {
			continue
		}

		texto := textoWakeupEntregas(enviar)
		errAv := d.Av.Avisar(ctx, pendencias.Destino{Coordenador: coord.Nome, Pane: pane}, texto)
		switch {
		case errAv == nil:
			if bo != nil {
				bo.Limpar(coord.Nome)
			}
			// Grava recibo atômico local (preservando emissor original) ANTES de confirmar na Central.
			for _, r := range reservadas {
				d.semMarca[r.Chave] = reciboWakeup{Emissor: emissor, Chave: r}
			}
			d.guardar()
			if errConf := d.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoEntregue, ""); errConf != nil {
				if primeiroErro == nil {
					primeiroErro = errConf
				}
			} else {
				for _, r := range reservadas {
					delete(d.semMarca, r.Chave)
				}
				d.guardar()
			}
			d.logf("wakeup de %d entrega(s) enviado a %s", len(enviar), coord.Nome)
		case errors.Is(errAv, pendencias.ErrOcupado), errors.Is(errAv, pendencias.ErrPreEnvio), errors.Is(errAv, pendencias.ErrSemCoordenador):
			_ = d.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoFalhaPreEnvio, errAv.Error())
			if bo != nil {
				bo.RegistrarFalha(coord.Nome)
			}
		case errors.Is(errAv, pendencias.ErrSemAvisador):
			_ = d.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoFalhaPreEnvio, errAv.Error())
		default:
			_ = d.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoIncerta, errAv.Error())
			if bo != nil {
				bo.RegistrarFalha(coord.Nome)
			}
			d.logf("wakeup incerto (%d entrega(s)) a %s: %v", len(enviar), coord.Nome, errAv)
		}
	}
	return primeiroErro
}

func textoWakeupEntregas(itens []entregaPendenteWakeup) string {
	if len(itens) == 1 {
		return fmt.Sprintf("[orq] entrega pendente: %s — confira com orq onda acompanhar %d", limparLinhaWakeup(itens[0].resumo, 220), itens[0].ondaID)
	}
	partes := make([]string, 0, len(itens))
	for _, it := range itens {
		partes = append(partes, limparLinhaWakeup(it.resumo, 90))
	}
	return fmt.Sprintf("[orq] %d entregas pendentes: %s — confira com orq onda acompanhar --todas", len(itens), limparLinhaWakeup(strings.Join(partes, "; "), 400))
}

func limparLinhaWakeup(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if output.UnsafeRune(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}
