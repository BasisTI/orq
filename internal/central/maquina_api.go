package central

import (
	"context"
	"strings"
)

// Componentes que falam com a API do orq servidor, separados no diagnóstico para que o uso de
// uma CLI nunca apague o aviso do daemon (nem derrube o estado operacional da máquina).
const (
	ComponenteDaemon = "daemon"
	ComponenteCLI    = "cli"
)

// Situações persistidas na tabela maquina_api_diagnostico.
const (
	DiagnosticoCompativel     = "compativel"
	DiagnosticoClienteAntigo  = "cliente_antigo"
	DiagnosticoServidorAntigo = "servidor_antigo"
)

// Situações derivadas de compatibilidade de API exibidas na Central.
const (
	SituacaoAPIAtual                  = "atual"
	SituacaoAPIAtualizacaoRecomendada = "atualizacao_recomendada"
	SituacaoAPIIncompativelCliente    = "incompativel_cliente"
	SituacaoAPIIncompativelServidor   = "incompativel_servidor"
	SituacaoAPIDesconhecida           = "desconhecida"
)

// PoliticaAPI descreve a janela de versões de protocolo aceita pelo servidor. Injetada pela camada
// de API/servidor na Store para evitar ciclo de importação entre central e api.
type PoliticaAPI struct {
	Atual     int
	Minima    int
	EncerraEm func(versaoCliente int) int
}

// ComponenteAPI resume a última versão de API observada de um componente (daemon ou CLI) na máquina.
type ComponenteAPI struct {
	Versao      int    `json:"versao"`
	Situacao    string `json:"situacao"`
	EncerraEm   int    `json:"encerra_em,omitempty"`
	ObservadoEm string `json:"observado_em,omitempty"`
	Acao        string `json:"acao,omitempty"`
}

// CompatibilidadeAPI descreve a situação de compatibilidade da máquina frente à janela da Central,
// preservando os campos legados do Snapshot v1 (api_cliente/api_servidor nulos quando online).
type CompatibilidadeAPI struct {
	Situacao       string         `json:"situacao"`
	VersaoServidor int            `json:"versao_servidor"`
	FaixaMin       int            `json:"faixa_min"`
	FaixaMax       int            `json:"faixa_max"`
	Daemon         *ComponenteAPI `json:"daemon,omitempty"`
	CLI            *ComponenteAPI `json:"cli,omitempty"`
}

type chaveVersaoAPI struct{}

// ComVersaoAPI anota no contexto a versão de protocolo negociada na chamada atual.
func ComVersaoAPI(ctx context.Context, versao int) context.Context {
	if versao <= 0 {
		return ctx
	}
	return context.WithValue(ctx, chaveVersaoAPI{}, versao)
}

// VersaoAPIDoContexto devolve a versão de protocolo da chamada atual, quando presente.
func VersaoAPIDoContexto(ctx context.Context) (int, bool) {
	v, ok := ctx.Value(chaveVersaoAPI{}).(int)
	return v, ok && v > 0
}

type linhaDiagnosticoAPI struct {
	maquinaID      int64
	componente     string
	situacao       string
	versaoCliente  int
	versaoServidor int
	observadoEm    string
}

// RegistrarDiagnosticoAPI registra o diagnóstico isolado de versão de API para um componente
// ("daemon" ou "cli") de uma máquina já registrada, sem tocar hostname, ultimo_heartbeat,
// token_maquina, usuario ou o diário de eventos.
func (s *Store) RegistrarDiagnosticoAPI(ctx context.Context, componente, situacao string, versaoCliente, versaoServidor int) error {
	if s.ultima < 28 {
		return nil
	}
	if componente != ComponenteDaemon && componente != ComponenteCLI {
		return nil
	}
	if situacao != DiagnosticoCompativel && situacao != DiagnosticoClienteAntigo && situacao != DiagnosticoServidorAntigo {
		return nil
	}
	if versaoCliente <= 0 || versaoServidor <= 0 {
		return nil
	}
	if _, _, ok := maquinaDoContexto(ctx); !ok {
		return nil
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := conferirToken(ctx, tx); err != nil {
			return err
		}
		id, err := maquinaLida(ctx, tx)
		if err != nil || id <= 0 {
			return err
		}
		if situacao == DiagnosticoCompativel {
			var atualSit string
			var atualCli, atualSrv int
			err := tx.QueryRowContext(ctx, `SELECT situacao, versao_cliente, versao_servidor FROM maquina_api_diagnostico WHERE maquina_id = ? AND componente = ?`, id, componente).
				Scan(&atualSit, &atualCli, &atualSrv)
			if err == nil && atualSit == situacao && atualCli == versaoCliente && atualSrv == versaoServidor {
				return nil
			}
			if err != nil && !semLinha(err) {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO maquina_api_diagnostico (maquina_id, componente, situacao, versao_cliente, versao_servidor, observado_em)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (maquina_id, componente) DO UPDATE SET
				situacao = excluded.situacao,
				versao_cliente = excluded.versao_cliente,
				versao_servidor = excluded.versao_servidor,
				observado_em = excluded.observado_em`,
			id, componente, situacao, versaoCliente, versaoServidor, s.agora())
		return err
	})
}

func (s *Store) carregarDiagnosticosAPI(ctx context.Context, q querier, ids []int64) (map[int64]map[string]linhaDiagnosticoAPI, error) {
	out := map[int64]map[string]linhaDiagnosticoAPI{}
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := q.QueryContext(ctx, `SELECT maquina_id, componente, situacao, versao_cliente, versao_servidor, observado_em
		FROM maquina_api_diagnostico WHERE maquina_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d linhaDiagnosticoAPI
		if err := rows.Scan(&d.maquinaID, &d.componente, &d.situacao, &d.versaoCliente, &d.versaoServidor, &d.observadoEm); err != nil {
			return nil, err
		}
		if out[d.maquinaID] == nil {
			out[d.maquinaID] = map[string]linhaDiagnosticoAPI{}
		}
		out[d.maquinaID][d.componente] = d
	}
	return out, rows.Err()
}

func classificarVersaoComponente(versao int, observadoEm string, pol *PoliticaAPI) *ComponenteAPI {
	if versao <= 0 || pol == nil || pol.Atual <= 0 {
		return nil
	}
	c := &ComponenteAPI{Versao: versao, ObservadoEm: observadoEm}
	switch {
	case versao < pol.Minima:
		c.Situacao = SituacaoAPIIncompativelCliente
		c.Acao = "orq upgrade"
	case versao > pol.Atual:
		c.Situacao = SituacaoAPIIncompativelServidor
		c.Acao = "atualize o orq servidor"
	case versao < pol.Atual:
		c.Situacao = SituacaoAPIAtualizacaoRecomendada
		if pol.EncerraEm != nil {
			c.EncerraEm = pol.EncerraEm(versao)
		}
		c.Acao = "orq upgrade"
	default:
		c.Situacao = SituacaoAPIAtual
	}
	return c
}

func componenteDeDiagnostico(d linhaDiagnosticoAPI, pol *PoliticaAPI) *ComponenteAPI {
	if pol != nil && pol.Atual > 0 && d.situacao != DiagnosticoCompativel && d.versaoServidor != pol.Atual {
		// Diagnóstico de incompatibilidade gravado quando o servidor era outra versão não vale como
		// diagnóstico atual.
		return nil
	}
	switch d.situacao {
	case DiagnosticoClienteAntigo:
		return &ComponenteAPI{
			Versao:      d.versaoCliente,
			Situacao:    SituacaoAPIIncompativelCliente,
			ObservadoEm: d.observadoEm,
			Acao:        "orq upgrade",
		}
	case DiagnosticoServidorAntigo:
		return &ComponenteAPI{
			Versao:      d.versaoCliente,
			Situacao:    SituacaoAPIIncompativelServidor,
			ObservadoEm: d.observadoEm,
			Acao:        "atualize o orq servidor",
		}
	case DiagnosticoCompativel:
		return classificarVersaoComponente(d.versaoCliente, d.observadoEm, pol)
	default:
		return nil
	}
}

func prioridadeSituacaoAPI(s string) int {
	switch s {
	case SituacaoAPIIncompativelCliente, SituacaoAPIIncompativelServidor:
		return 4
	case SituacaoAPIAtualizacaoRecomendada:
		return 3
	case SituacaoAPIAtual:
		return 2
	default:
		return 1
	}
}

func montarCompatibilidadeAPI(pol *PoliticaAPI, pulsoVersao *int, pulsoEm *string, erroCliente, erroServidor *int, erroAtivo bool, diags map[string]linhaDiagnosticoAPI, daemonIncompat *linhaDiagnosticoAPI) *CompatibilidadeAPI {
	if pol == nil || pol.Atual <= 0 {
		return nil
	}
	comp := &CompatibilidadeAPI{
		Situacao:       SituacaoAPIDesconhecida,
		VersaoServidor: pol.Atual,
		FaixaMin:       pol.Minima,
		FaixaMax:       pol.Atual,
	}
	switch {
	case daemonIncompat != nil:
		comp.Daemon = componenteDeDiagnostico(*daemonIncompat, pol)
	case erroAtivo && erroCliente != nil && erroServidor != nil && *erroServidor == pol.Atual:
		comp.Daemon = &ComponenteAPI{
			Versao:   *erroCliente,
			Situacao: SituacaoAPIIncompativelCliente,
			Acao:     "orq upgrade",
		}
	case pulsoVersao != nil:
		obs := ""
		if pulsoEm != nil {
			obs = *pulsoEm
		}
		comp.Daemon = classificarVersaoComponente(*pulsoVersao, obs, pol)
	}
	if dCLI, ok := diags[ComponenteCLI]; ok {
		comp.CLI = componenteDeDiagnostico(dCLI, pol)
	}
	melhor := SituacaoAPIDesconhecida
	for _, c := range []*ComponenteAPI{comp.Daemon, comp.CLI} {
		if c != nil && prioridadeSituacaoAPI(c.Situacao) > prioridadeSituacaoAPI(melhor) {
			melhor = c.Situacao
		}
	}
	comp.Situacao = melhor
	return comp
}
