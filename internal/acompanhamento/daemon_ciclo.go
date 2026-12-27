package acompanhamento

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/limpeza"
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
	// O produtor legado também roda sem máquina registrada. Só o daemon
	// identificado pode avaliar ou recolher ocorrências na sua máquina.
	identificada := false
	for _, m := range snap.Maquinas {
		if m.Esta {
			identificada = true
			break
		}
	}
	var primeiroErro error
	avaliar := func(id int64) {
		if !identificada {
			return
		}
		c, cancel := context.WithTimeout(ctx, PrazoPorAlvoPadrao)
		defer cancel()
		if err := p.St.AvaliarVigilancia(c, id); err != nil && primeiroErro == nil {
			primeiroErro = err
		}
	}
	avaliar(0)
	for _, coord := range snap.Coordenadores {
		for _, o := range coord.Ondas {
			if o.EncerradaEm != nil {
				continue
			}
			if _, err := p.St.VerificarEsperasTecnicas(ctx, o.ID); err != nil && primeiroErro == nil {
				primeiroErro = err
			}
			alvos, err := p.descobrirAlvosOnda(ctx, o)
			if err != nil {
				avaliar(o.ID)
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
			avaliar(o.ID)
			if len(alvos) == 0 {
				// Mesmo sem alvos ativos de worker, verifica reservas próximas de vencer na onda.
				_, _ = p.St.VerificarReservasAcompanhamento(ctx, o.ID, p.Config.normalizar().MargemReserva)
			}
		}
	}
	return primeiroErro
}

func (p *Produtor) descobrirAlvosOnda(ctx context.Context, o central.Onda) ([]AlvoObservacaoWorker, error) {
	reservas, err := p.St.ListarReservas(ctx, central.FiltroReservas{OndaID: o.ID})
	if err != nil {
		return nil, err
	}
	despachos, err := p.St.ConsultarDespachoExecucao(ctx, nil, central.FiltroDespachoExecucao{OndaID: o.ID})
	if err != nil {
		return nil, err
	}
	despPorReserva := map[int64]central.DespachoExecucao{}
	for _, d := range despachos {
		if d.ReservaID != nil && *d.ReservaID > 0 && d.ID > despPorReserva[*d.ReservaID].ID {
			despPorReserva[*d.ReservaID] = d
		}
	}
	porUS := map[string]central.US{}
	for _, u := range o.US {
		porUS[u.Chave] = u
	}
	var alvos []AlvoObservacaoWorker
	for _, r := range reservas {
		if r.Projeto == "" || r.Ref <= 0 || !filepath.IsLocal(r.Projeto) || filepath.Base(r.Projeto) != r.Projeto {
			continue
		}
		u := refs.US{Projeto: r.Projeto, Ref: r.Ref}
		atual := porUS[u.Chave()]
		ciclo := atual.Ciclo
		papel := ""
		rodada := 0
		if r.Papel != nil {
			papel = *r.Papel
		}
		if atual.Papel != nil && *atual.Papel == papel && atual.Rodada != nil {
			rodada = *atual.Rodada
		}
		inicio, err := time.Parse(time.RFC3339, r.CriadaEm)
		if err != nil {
			continue
		}
		desp, controlado := despPorReserva[r.ID]
		if controlado {
			if desp.EnviadoEm == nil || desp.OndaID != o.ID || desp.Projeto != u.Projeto || desp.Ref != u.Ref {
				continue
			}
			ciclo, rodada, papel = desp.Ciclo, desp.Rodada, desp.Papel
			if t, e := time.Parse(time.RFC3339, *desp.EnviadoEm); e == nil && t.After(inicio) {
				inicio = t
			}
		}
		if ciclo < 1 || papel == "" || (r.Estado != central.ReservaAtiva && !controlado) {
			continue
		}
		alvo := AlvoObservacaoWorker{
			OndaID:         o.ID,
			US:             u,
			Ciclo:          ciclo,
			Rodada:         rodada,
			InicioEpoch:    inicio.Unix(),
			Historica:      r.Estado != central.ReservaAtiva || ciclo != atual.Ciclo,
			VenceEm:        r.VenceEm,
			Papel:          papel,
			ReservaID:      r.ID,
			ReservaGeracao: r.Geracao,
			VersaoEntrega:  1,
		}
		if r.PaneID != nil {
			alvo.PaneEsperado = *r.PaneID
		}
		if controlado {
			alvo.VersaoEntrega = desp.VersaoEntrega
			alvo.DespachoID = desp.ID
			if desp.VersaoEntrega > 0 {
				alvo.VersaoEntrega = desp.VersaoEntrega
			}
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
				if rel, err := filepath.Rel(p.TrabalhoDir, *desp.PacoteCaminho); p.TrabalhoDir != "" && err == nil && filepath.IsLocal(rel) {
					alvo.RelatorioPath = filepath.Join(filepath.Dir(*desp.PacoteCaminho), "relatorio.md")
				}
			}
		}
		if !alvo.Historica && alvo.Agente == "" && p.TrabalhoDir != "" {
			// B5: consulta recursos.json da US para resolver nomes personalizados registrados.
			if nomeRec := resolverAgenteEmRecursos(p.TrabalhoDir, u, papel); nomeRec != "" {
				alvo.Agente = nomeRec
			}
		}
		if alvo.Agente == "" {
			// B5: usa a convenção real da #148 (executor/revisor/planejador), nunca o nome literal do papel.
			alvo.Agente = agenteConvencionalPorPapel(r.Ref, papel)
			if alvo.PaneEsperado == "" {
				alvo.AgenteInferido = true
			}
		}
		if alvo.RelatorioPath == "" && p.TrabalhoDir != "" && alvo.Rodada > 0 {
			// B5: fallback determinístico do caminho do relatório na pasta de trabalho quando não há PacoteCaminho.
			alvo.RelatorioPath = caminhoRelatorioPadrao(p.TrabalhoDir, u, papel, alvo.Rodada)
		}
		alvos = append(alvos, alvo)
	}
	return alvos, nil
}

func sufixoAgentePorPapel(papel string) string {
	switch strings.ToLower(strings.TrimSpace(papel)) {
	case "revisao", "revisor":
		return "revisor"
	case "planejamento", "planejador":
		return "planejador"
	default:
		return "executor"
	}
}

func agenteConvencionalPorPapel(ref int, papel string) string {
	return fmt.Sprintf("tg-%d_%s", ref, sufixoAgentePorPapel(papel))
}

func resolverAgenteEmRecursos(trabalhoDir string, u refs.US, papel string) string {
	rz := limpeza.Raizes{Trabalho: trabalhoDir, Tmp: "/tmp/orq"}
	rec, err := limpeza.LerRecursos(rz.Arquivo(u), u)
	if err != nil || rec == nil || len(rec.Panes) == 0 {
		return ""
	}
	suf := "_" + sufixoAgentePorPapel(papel)
	for _, p := range rec.Panes {
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(p)), suf) {
			return strings.TrimSpace(p)
		}
	}
	// Se houver apenas um pane registrado na US para esta tentativa, usa-o (nome personalizado).
	if len(rec.Panes) == 1 {
		return strings.TrimSpace(rec.Panes[0])
	}
	return ""
}

func caminhoRelatorioPadrao(trabalhoDir string, u refs.US, papel string, rodada int) string {
	if rodada <= 0 {
		return ""
	}
	sub := "implementacao"
	switch strings.ToLower(strings.TrimSpace(papel)) {
	case "revisao", "revisor":
		sub = "revisao"
	case "planejamento", "planejador":
		sub = "planejamento"
	}
	return filepath.Join(trabalhoDir, u.Projeto, refs.Exibir(u.Ref), sub, fmt.Sprintf("r%d", rodada), "relatorio.md")
}
