package acompanhamento

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// FonteEventos abstrai a comunicação do consumidor com o servidor (long-polling ou RPC direto em testes).
type FonteEventos interface {
	EsperarAcompanhamento(ctx context.Context, coord *central.Coordenador, req central.PedidoConsultaAcompanhamento, espera time.Duration) (central.RespostaAcompanhamento, error)
	ConfirmarCursorAcompanhamento(ctx context.Context, req central.PedidoConfirmacaoCursor) (central.ResultadoConfirmacaoCursor, error)
}

// OpcoesConsumidor configura uma execução de acompanhamento (`orq onda acompanhar` / `orq us acompanhar`).
type OpcoesConsumidor struct {
	Coord            *central.Coordenador
	Consumidor       string
	OndaID           int64
	US               *refs.US
	Ciclo            int
	LimitePorLote    int
	LimiteTotal      time.Duration // teto obrigatório (nunca espera indefinida)
	EsperaPorPedido  time.Duration // até api.EsperaMaxima (20s)
	IntervaloReconex time.Duration
	AteMudanca       bool // sai no primeiro lote com mudança relevante, reconciliação ou fonte indisponível
	SomenteLeitura   bool
	Exclusivo        bool
	Titular          string
	VerificarReserva bool
	MargemReservaS   int
	ConfirmarAuto    bool // confirma o prefixo APÓS OnLote retornar nil
}

// ResultadoConsumidor resume a execução do consumidor ao final da janela.
type ResultadoConsumidor struct {
	UltimaResposta central.RespostaAcompanhamento `json:"ultima_resposta"`
	EventosLidos   int                            `json:"eventos_lidos"`
	Reconexoes     int                            `json:"reconexoes"`
	MotivoSaida    string                         `json:"motivo_saida"` // mudanca_relevante | reconciliacao | fonte_indisponivel | estado_desconhecido | limite | cancelado | erro_incompativel
}

// Acompanhar executa o laço de acompanhamento orientado a eventos, usando long-polling sem
// consultas completas periódicas pelo agente. Chama onLote para cada resposta recebida e só
// confirma o cursor na Store DEPOIS de onLote concluir com sucesso (garantindo entrega repetível
// com efeito único e zero perda de eventos em quedas antes/depois da saída).
func Acompanhar(ctx context.Context, fonte FonteEventos, opts OpcoesConsumidor, onLote func(central.RespostaAcompanhamento) error) (ResultadoConsumidor, error) {
	if opts.LimiteTotal <= 0 || opts.LimiteTotal > 2*time.Hour {
		opts.LimiteTotal = 10 * time.Minute
	}
	if opts.EsperaPorPedido <= 0 || opts.EsperaPorPedido > api.EsperaMaxima {
		opts.EsperaPorPedido = api.EsperaMaxima
	}
	if opts.IntervaloReconex <= 0 {
		opts.IntervaloReconex = 500 * time.Millisecond
	}
	if opts.Consumidor == "" {
		opts.Consumidor = "coordenador"
	}

	ctxPrazo, cancelar := context.WithTimeout(ctx, opts.LimiteTotal)
	defer cancelar()

	var res ResultadoConsumidor
	var ultimaHistoria string

	for {
		if ctxPrazo.Err() != nil {
			if ctx.Err() != nil {
				res.MotivoSaida = "cancelado"
			} else {
				res.MotivoSaida = "limite"
			}
			return res, nil
		}

		req := opts.pedido(ultimaHistoria)
		resp, err := fonte.EsperarAcompanhamento(ctxPrazo, opts.Coord, req, opts.EsperaPorPedido)
		if err != nil {
			if ctxPrazo.Err() != nil {
				if ctx.Err() != nil {
					res.MotivoSaida = "cancelado"
				} else {
					res.MotivoSaida = "limite"
				}
				return res, nil
			}
			oe := output.AsError(err)
			// Separa incompatibilidade de versão / acesso (não faz retry infinito) de falha transitória de rede.
			switch oe.Code {
			case "operacao_incompativel_versao", "servidor_desatualizado", "cliente_desatualizado",
				central.CodigoOndaNaoEncontrada, central.CodigoSomenteComunicacao, "uso", "nao_encontrado":
				res.MotivoSaida = "erro_incompativel"
				return res, err
			}
			res.Reconexoes++
			select {
			case <-ctxPrazo.Done():
			case <-time.After(opts.IntervaloReconex):
			}
			continue
		}

		ultimaHistoria = resp.GeracaoHistoria
		res.UltimaResposta = resp
		res.EventosLidos += len(resp.Eventos)

		if onLote != nil {
			if err := onLote(resp); err != nil {
				// Falha ao apresentar/processar o lote: NÃO confirma cursor, permitindo reapresentação segura.
				return res, err
			}
		}

		// Confirma explicitamente apenas o prefixo efetivamente oferecido e processado.
		if opts.ConfirmarAuto && !opts.SomenteLeitura && resp.Permissoes.PodeOperar && resp.OferecidoAteSeq > resp.CursorConfirmado {
			errConf := opts.confirmar(ctxPrazo, fonte, resp)
			if errConf != nil {
				oe := output.AsError(errConf)
				// Conflito de cursor/história: relê na próxima volta sem perder eventos.
				if errors.Is(errConf, context.Canceled) || errors.Is(errConf, context.DeadlineExceeded) {
					res.MotivoSaida = "cancelado"
					return res, nil
				}
				if oe.Code == "cursor_conflito" || oe.Code == "historia_alterada" || oe.Code == "lote_divergente" {
					ultimaHistoria = ""
					continue
				}
				return res, fmt.Errorf("confirmar cursor: %w", errConf)
			}
		}

		if opts.AteMudanca {
			switch {
			case len(resp.Eventos) > 0:
				res.MotivoSaida = central.EsperaMudancaRelevante
				return res, nil
			case resp.ReconciliacaoNecessaria:
				res.MotivoSaida = "reconciliacao"
				return res, nil
			case resp.EstadoEspera == central.EsperaFonteIndisponivel:
				res.MotivoSaida = central.EsperaFonteIndisponivel
				return res, nil
			case resp.EstadoEspera == central.EsperaEstadoDesconhecido:
				res.MotivoSaida = central.EsperaEstadoDesconhecido
				return res, nil
			}
		}
	}
}

func (opts OpcoesConsumidor) pedido(ultimaHistoria string) central.PedidoConsultaAcompanhamento {
	return central.PedidoConsultaAcompanhamento{
		Consumidor:         opts.Consumidor,
		OndaID:             opts.OndaID,
		US:                 opts.US,
		Ciclo:              opts.Ciclo,
		GeracaoHistoria:    ultimaHistoria,
		Limite:             opts.LimitePorLote,
		OferecerLote:       !opts.SomenteLeitura,
		Titular:            opts.Titular,
		Exclusivo:          opts.Exclusivo,
		VerificarReservas:  opts.VerificarReserva,
		MargemReservaS:     opts.MargemReservaS,
		SomenteLeituraPura: opts.SomenteLeitura,
	}

}
func (opts OpcoesConsumidor) confirmar(ctxPrazo context.Context, fonte FonteEventos, resp central.RespostaAcompanhamento) error {
	_, err := fonte.ConfirmarCursorAcompanhamento(ctxPrazo, central.PedidoConfirmacaoCursor{
		Consumidor:      opts.Consumidor,
		OndaID:          resp.OndaID,
		US:              opts.US,
		Ciclo:           opts.Ciclo,
		GeracaoHistoria: resp.GeracaoHistoria,
		EsperadoSeq:     resp.CursorConfirmado,
		ConfirmarSeq:    resp.OferecidoAteSeq,
		LoteID:          resp.LoteID,
		Titular:         opts.Titular,
	})

	return err
}
