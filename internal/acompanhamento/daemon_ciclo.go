package acompanhamento

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// PrazoPorAlvoPadrao limita cada observação individual para que uma fonte lenta numa US
// nunca bloqueie o acompanhamento das demais US da onda (T6/B5).
const PrazoPorAlvoPadrao = 10 * time.Second

// Ciclo implementa a interface `interface{ Ciclo(context.Context) error }` acoplada ao
// `enriquecer.Daemon` (B5). Descobre automaticamente ondas abertas próprias da máquina,
// suas reservas ativas e despachos vinculados, executa observação estritamente passiva
// com isolamento de timeout por alvo e registra métricas internas.
func (p *Produtor) Ciclo(ctx context.Context) error {
	if p == nil || p.St == nil {
		return nil
	}
	snap, err := p.St.SnapshotProprio(ctx, false)
	if err != nil {
		return err
	}
	var primeiroErro error
	for _, coord := range snap.Coordenadores {
		for _, o := range coord.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			alvos, err := p.descobrirAlvosOnda(ctx, o)
			if err != nil {
				if primeiroErro == nil {
					primeiroErro = err
				}
				continue
			}
			// Garante verificação de pendências abertas usando a própria Store quando não injetada.
			if p.PendAbertaUS == nil {
				p.PendAbertaUS = func(ctxP context.Context, ondaID int64, u refs.US) (bool, error) {
					pends, errP := p.St.ListarPendencias(ctxP, central.FiltroPendencias{OndaID: ondaID, Abertas: true})
					if errP != nil {
						return false, errP
					}
					alvoUS := u.Chave()
					for _, pd := range pends {
						if pd.US == alvoUS && pd.Aberta && pd.RespondidaEm == nil {
							return true, nil
						}
					}
					return false, nil
				}
			}
			// Observa cada alvo com prazo próprio para que uma fonte lenta em uma US não trave outra US.
			for _, alvo := range alvos {
				alvoCtx, cancelar := context.WithTimeout(ctx, PrazoPorAlvoPadrao)
				_, errObs := p.ObservarAlvos(alvoCtx, o.ID, []AlvoObservacaoWorker{alvo})
				cancelar()
				if errObs != nil && primeiroErro == nil {
					primeiroErro = errObs
				}
			}
			if len(alvos) == 0 {
				// Mesmo sem alvos ativos de worker, verifica reservas próximas de vencer na onda.
				_, _ = p.St.VerificarReservasAcompanhamento(ctx, o.ID, p.Config.normalizar().MargemReserva)
			}
		}
	}
	return primeiroErro
}

func (p *Produtor) descobrirAlvosOnda(ctx context.Context, o central.Onda) ([]AlvoObservacaoWorker, error) {
	reservas, err := p.St.ListarReservas(ctx, central.FiltroReservas{OndaID: o.ID, ApenasAtivas: true})
	if err != nil {
		return nil, err
	}
	despachos, _ := p.St.ConsultarDespachoExecucao(ctx, nil, central.FiltroDespachoExecucao{OndaID: o.ID})
	despPorReserva := map[int64]central.DespachoExecucao{}
	for _, d := range despachos {
		if d.ReservaID != nil && *d.ReservaID > 0 {
			despPorReserva[*d.ReservaID] = d
		}
	}
	cicloPorUS := map[string]int{}
	for _, u := range o.US {
		c := u.Ciclo
		if c <= 0 {
			c = 1
		}
		cicloPorUS[u.Chave] = c
	}

	var alvos []AlvoObservacaoWorker
	for _, r := range reservas {
		if r.Projeto == "" || r.Ref <= 0 {
			continue
		}
		u := refs.US{Projeto: r.Projeto, Ref: r.Ref}
		ciclo := cicloPorUS[u.Chave()]
		if ciclo <= 0 {
			ciclo = 1
		}
		papel := ""
		if r.Papel != nil {
			papel = *r.Papel
		}
		if papel == "" {
			if r.Classe == central.ClasseRevisor {
				papel = "revisao"
			} else {
				papel = "implementacao"
			}
		}
		alvo := AlvoObservacaoWorker{
			OndaID:         o.ID,
			US:             u,
			Ciclo:          ciclo,
			Rodada:         1,
			Papel:          papel,
			ReservaID:      r.ID,
			ReservaGeracao: r.Geracao,
			VersaoEntrega:  1,
		}
		if r.PaneID != nil {
			alvo.PaneEsperado = *r.PaneID
		}
		if desp, ok := despPorReserva[r.ID]; ok {
			alvo.DespachoID = desp.ID
			if desp.Rodada > 0 {
				alvo.Rodada = desp.Rodada
			}
			if desp.AgenteNome != nil {
				alvo.Agente = *desp.AgenteNome
			}
			if desp.PaneID != nil && *desp.PaneID != "" {
				alvo.PaneEsperado = *desp.PaneID
			}
			if desp.SessaoID != nil {
				alvo.SessaoEsperada = *desp.SessaoID
			}
			if desp.SHA != "" {
				alvo.SHAEsperado = desp.SHA
			}
			if desp.PRURL != "" {
				alvo.PREsperada = desp.PRURL
			}
			if desp.PacoteCaminho != nil && strings.TrimSpace(*desp.PacoteCaminho) != "" {
				alvo.RelatorioPath = filepath.Join(filepath.Dir(*desp.PacoteCaminho), "relatorio.md")
			}
		}
		if alvo.Agente == "" {
			// Fallback conservador de nome de agente quando não houve despacho_execucao da #148.
			alvo.Agente = fmt.Sprintf("tg-%d_%s", r.Ref, papel)
		}
		alvos = append(alvos, alvo)
	}
	return alvos, nil
}
