package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
)

// Servico orquestra os 9 subcomandos `orq worker *`, unindo resolução Opção C,
// fallback guiado pela Central em `sumiu`, observabilidade e montagem do envelope JSON.
type Servico struct {
	Env               func(string) string
	Backends          map[string]Backend
	Store             ConsultaCentral // opcional; nil ou offline nunca bloqueia o caminho quente
	ConfigPath        string
	WorkDir           string
	Now               func() time.Time
	TimeoutTelemetria time.Duration // teto curto do reporte best-effort (padrão 200ms)
}

func (s *Servico) agora() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Servico) ts() string { return s.agora().Format(time.RFC3339) }

func (s *Servico) obterBackend(nome string) (Backend, error) {
	if s.Backends != nil {
		if b, ok := s.Backends[nome]; ok && b != nil {
			return b, nil
		}
	}
	return nil, &ErroBackend{
		Codigo:   "erro_backend",
		Mensagem: fmt.Sprintf("adaptador para backend %q não configurado", nome),
		ExitCode: ExitErroBackend,
	}
}

func (s *Servico) resolver(ctx context.Context, flagBackend, nomeAlvo string, ondaID int64) (ResolucaoBackend, *Resultado) {
	res, erro := ResolverBackend(ctx, PedidoResolucao{
		FlagBackend: flagBackend,
		NomeAlvo:    nomeAlvo,
		OndaID:      ondaID,
		Env:         s.Env,
		Store:       s.Store,
		ConfigPath:  s.ConfigPath,
		WorkDir:     s.WorkDir,
	})
	if erro != nil {
		sinal := erro.Codigo
		if sinal == "" {
			sinal = "uso"
		}
		return ResolucaoBackend{}, &Resultado{
			Envelope: Envelope{
				OK:        false,
				Sinal:     sinal,
				Resumo:    erro.Mensagem,
				Timestamp: s.ts(),
				Dados:     map[string]any{},
				Avisos:    []string{},
				Erro:      erro,
			},
			ExitCode: ExitUso,
		}
	}
	return res, nil
}

// tentarFallbackCentral tenta redirecionar para o outro backend quando uma operação
// em worker existente falha com ErrSumiu no backend resolvido pelo ambiente (passo 3).
func (s *Servico) tentarFallbackCentral(ctx context.Context, res ResolucaoBackend, nome string, ondaID int64) (ResolucaoBackend, bool) {
	if !res.DoAmbienteTerm || s.Store == nil || strings.TrimSpace(nome) == "" {
		return res, false
	}
	w, err := s.Store.ConsultarWorkerAtivo(ctx, central.FiltroWorkerAtivo{
		Nome:   strings.TrimSpace(nome),
		OndaID: ondaID,
	})
	if err != nil || w == nil || !w.Ativo || w.Nome != strings.TrimSpace(nome) || strings.TrimSpace(w.IDNativo) == "" {
		return res, false
	}
	nb, err := NormalizarBackend(w.Backend)
	if err != nil || nb == res.Backend {
		return res, false
	}
	aviso := fmt.Sprintf("worker %q não encontrado em %s; redirecionado via Central para %s (id %s)", nome, res.Backend, nb, w.IDNativo)
	return ResolucaoBackend{
		Backend:       nb,
		Origem:        OrigemCentralFallback,
		RegistroAtivo: w,
		Avisos:        append(append([]string(nil), res.Avisos...), aviso),
	}, true
}

func (s *Servico) erroParaResultado(res ResolucaoBackend, nome string, err error) Resultado {
	var eb *ErroBackend
	if errors.As(err, &eb) {
		var wi *WorkerInfo
		if strings.TrimSpace(nome) != "" {
			st := ""
			if eb.Codigo == "sumiu" {
				st = EstadoSumiu
			}
			wi = &WorkerInfo{Nome: nome, Estado: st}
		}
		exit := eb.ExitCode
		if exit <= 0 {
			exit = ExitErroBackend
		}
		return Resultado{
			Envelope: Envelope{
				OK:            false,
				Sinal:         eb.Codigo,
				Resumo:        eb.Mensagem,
				Backend:       res.Backend,
				BackendOrigem: res.Origem,
				Worker:        wi,
				Timestamp:     s.ts(),
				Dados:         map[string]any{},
				Avisos:        nonNilSlice(res.Avisos),
				Erro: &ErroDetalhes{
					Codigo:   eb.Codigo,
					Mensagem: eb.Mensagem,
					Dica:     eb.Dica,
					Nativo:   eb.Nativo,
				},
			},
			ExitCode: exit,
		}
	}
	return Resultado{
		Envelope: Envelope{
			OK:            false,
			Sinal:         "erro_backend",
			Resumo:        err.Error(),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Timestamp:     s.ts(),
			Dados:         map[string]any{},
			Avisos:        nonNilSlice(res.Avisos),
			Erro: &ErroDetalhes{
				Codigo:   "erro_backend",
				Mensagem: err.Error(),
			},
		},
		ExitCode: ExitErroBackend,
	}
}

// Abrir executa `orq worker abrir <nome>`.
func (s *Servico) Abrir(ctx context.Context, flagBackend string, op OpcoesAbrir) Resultado {
	if strings.TrimSpace(op.Nome) == "" {
		return s.erroUso("nome do worker obrigatório", "use: orq worker abrir <nome> [flags]")
	}
	if guarda := ValidarGuardasHarness(op.Harness, op.Args); guarda != nil {
		return Resultado{
			Envelope: Envelope{
				OK:        false,
				Sinal:     guarda.Codigo,
				Resumo:    guarda.Mensagem,
				Timestamp: s.ts(),
				Dados:     map[string]any{},
				Avisos:    []string{},
				Erro:      guarda,
			},
			ExitCode: ExitUso,
		}
	}

	res, errRes := s.resolver(ctx, flagBackend, "", op.Onda)
	if errRes != nil {
		return *errRes
	}
	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, op.Nome, err)
	}

	if op.Familia == "" {
		op.Familia = InferirFamilia(op.Harness, op.Modelo)
	}
	ra, err := be.Abrir(ctx, op)
	if err != nil {
		return s.erroParaResultado(res, op.Nome, err)
	}

	avisos := append(nonNilSlice(res.Avisos), ra.Avisos...)
	if s.Store != nil {
		_, errReg := s.Store.RegistrarWorker(ctx, central.WorkerRegistro{
			OndaID:       op.Onda,
			Nome:         ra.Worker.Nome,
			Backend:      res.Backend,
			IDNativo:     ra.Worker.ID,
			CoreID:       ra.CoreID,
			CanalRuntime: ra.CanalRuntime,
			Sessao:       ra.Worker.Sessao,
			Estado:       ra.Worker.Estado,
			Harness:      ra.Worker.Harness,
			Modelo:       ra.Worker.Modelo,
			Esforco:      ra.Worker.Esforco,
			Papel:        ra.Worker.Papel,
			Alias:        ra.Worker.Alias,
			Familia:      ra.Worker.Familia,
			US:           ra.Worker.US,
			Rodada:       ra.Worker.Rodada,
			Rotulo:       op.Rotulo,
			Tab:          ra.Tab,
			Cwd:          op.Cwd,
			IniciadoEm:   ra.Worker.IniciadoEm,
		})
		if errReg != nil {
			avisos = append(avisos, fmt.Sprintf("Central indisponível para registrar worker: %v", errReg))
		}
	}

	w := ra.Worker
	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "iniciado",
			Resumo:        fmt.Sprintf("worker %s iniciado no backend %s (%s)", w.Nome, res.Backend, w.ID),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"layout_aplicado": ra.LayoutAplicado,
				"tab":             ra.Tab,
				"harness":         w.Harness,
				"modelo":          w.Modelo,
				"esforco":         w.Esforco,
				"iniciado_em":     w.IniciadoEm,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

func vinculoDe(nome string, reg *central.WorkerSessao) VinculoAlvo {
	v := VinculoAlvo{NomeEsperado: strings.TrimSpace(nome)}
	if reg != nil {
		v.IDNativo = strings.TrimSpace(reg.IDNativo)
		v.CoreID = strings.TrimSpace(reg.CoreID)
		v.CanalRuntime = strings.TrimSpace(reg.CanalRuntime)
		v.DaCentral = true
	}
	return v
}

// reportarEnvio registra a tentativa de `orq worker enviar` em modo estritamente best-effort:
// nunca altera exit codes, usa teto curto (padrão 200ms) para não atrasar o caminho quente
// quando a Central está offline/travada e nunca envia texto de prompt/saída.
func (s *Servico) reportarEnvio(ctx context.Context, ondaID int64, backend, harness, sinal string, ok bool, duracaoMs int64) {
	if s.Store == nil {
		return
	}
	reg, suporta := s.Store.(RegistradorEnvioWorker)
	if !suporta {
		return
	}
	timeout := s.TimeoutTelemetria
	if timeout <= 0 {
		timeout = 200 * time.Millisecond
	}
	rCtx, cancelar := context.WithTimeout(ctx, timeout)
	defer cancelar()
	_ = reg.RegistrarEnvioWorker(rCtx, central.EnvioWorkerEvento{
		OndaID:     ondaID,
		Backend:    backend,
		Harness:    harness,
		Sinal:      sinal,
		OK:         ok,
		DuracaoMs:  duracaoMs,
		OcorridoEm: s.ts(),
	})
}

// Enviar executa `orq worker enviar <nome> [<texto>]`.
func (s *Servico) Enviar(ctx context.Context, flagBackend string, ondaID int64, nome string, op OpcoesEnviar) Resultado {
	inicio := time.Now()
	if strings.TrimSpace(nome) == "" {
		return s.erroUso("nome do worker obrigatório", "use: orq worker enviar <nome> <texto>")
	}
	if strings.TrimSpace(op.Texto) == "" {
		return s.erroUso("texto do prompt obrigatório", "passe <texto> ou --arquivo <caminho>")
	}

	res, errRes := s.resolver(ctx, flagBackend, nome, ondaID)
	if errRes != nil {
		s.reportarEnvio(ctx, ondaID, "desconhecido", "", errRes.Envelope.Sinal, false, time.Since(inicio).Milliseconds())
		return *errRes
	}
	alvo := nome
	harness := ""
	if res.RegistroAtivo != nil {
		if strings.TrimSpace(res.RegistroAtivo.IDNativo) != "" {
			alvo = res.RegistroAtivo.IDNativo
		}
		harness = res.RegistroAtivo.Harness
	}
	op.Alvo = alvo
	op.Vinculo = vinculoDe(nome, res.RegistroAtivo)

	be, err := s.obterBackend(res.Backend)
	if err != nil {
		out := s.erroParaResultado(res, nome, err)
		s.reportarEnvio(ctx, ondaID, res.Backend, harness, out.Envelope.Sinal, false, time.Since(inicio).Milliseconds())
		return out
	}
	re, err := be.Enviar(ctx, op)
	if err != nil && errors.Is(err, ErrSumiu) {
		if fbRes, ok := s.tentarFallbackCentral(ctx, res, nome, ondaID); ok {
			res = fbRes
			op.Alvo = fbRes.RegistroAtivo.IDNativo
			op.Vinculo = vinculoDe(nome, fbRes.RegistroAtivo)
			if fbRes.RegistroAtivo.Harness != "" {
				harness = fbRes.RegistroAtivo.Harness
			}
			be, err = s.obterBackend(res.Backend)
			if err == nil {
				re, err = be.Enviar(ctx, op)
			}
		}
	}
	if err != nil {
		out := s.erroParaResultado(res, nome, err)
		s.reportarEnvio(ctx, ondaID, res.Backend, harness, out.Envelope.Sinal, false, time.Since(inicio).Milliseconds())
		return out
	}

	w := mesclarMetadados(re.Worker, res.RegistroAtivo)
	w.Nome = firstNonEmpty(w.Nome, nome)
	if w.Harness != "" {
		harness = w.Harness
	}
	avisos := append(nonNilSlice(res.Avisos), re.Avisos...)

	if s.Store != nil {
		if atual, errUpd := s.Store.AtualizarWorker(ctx, central.WorkerAtualizacao{
			OndaID:        ondaID,
			Nome:          w.Nome,
			Backend:       res.Backend,
			IDNativo:      w.ID,
			Sessao:        w.Sessao,
			Estado:        w.Estado,
			Evento:        "enviar",
			UltimoEnvioEm: re.EnviadoEm,
			DuracaoMs:     re.DuracaoMs,
			AtualizadoEm:  w.AtualizadoEm,
			LimparOcioso:  w.Estado == EstadoWorking,
			Sinal:         re.Sinal,
		}); errUpd == nil {
			w = mesclarMetadados(w, &atual)
		}
	}
	durMs := re.DuracaoMs
	if durMs <= 0 {
		durMs = time.Since(inicio).Milliseconds()
	}
	s.reportarEnvio(ctx, ondaID, res.Backend, harness, re.Sinal, true, durMs)

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         re.Sinal,
			Resumo:        fmt.Sprintf("prompt entregue ao worker %s (%s)", w.Nome, re.Sinal),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"confirmado_working": re.ConfirmadoWorking,
				"codigo_nativo":      re.CodigoNativo,
				"enviado_em":         re.EnviadoEm,
				"duracao_ms":         re.DuracaoMs,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

// Tecla executa `orq worker tecla <nome> <tecla...>`.
func (s *Servico) Tecla(ctx context.Context, flagBackend string, ondaID int64, nome string, teclas []string, timeout time.Duration) Resultado {
	if strings.TrimSpace(nome) == "" || len(teclas) == 0 {
		return s.erroUso("nome do worker e ao menos uma tecla são obrigatórios", "use: orq worker tecla <nome> <tecla...>")
	}
	norm := make([]string, 0, len(teclas))
	for _, raw := range teclas {
		t, err := NormalizarTecla(raw)
		if err != nil {
			return s.erroUso(err.Error(), "informe teclas válidas como enter, esc, up, down, ctrl+c")
		}
		norm = append(norm, t)
	}

	res, errRes := s.resolver(ctx, flagBackend, nome, ondaID)
	if errRes != nil {
		return *errRes
	}
	alvo := nome
	if res.RegistroAtivo != nil && strings.TrimSpace(res.RegistroAtivo.IDNativo) != "" {
		alvo = res.RegistroAtivo.IDNativo
	}
	op := OpcoesTecla{Alvo: alvo, Vinculo: vinculoDe(nome, res.RegistroAtivo), Teclas: norm, Timeout: timeout}

	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}
	w, avisosBe, err := be.Tecla(ctx, op)
	if err != nil && errors.Is(err, ErrSumiu) {
		if fbRes, ok := s.tentarFallbackCentral(ctx, res, nome, ondaID); ok {
			res = fbRes
			op.Alvo = fbRes.RegistroAtivo.IDNativo
			op.Vinculo = vinculoDe(nome, fbRes.RegistroAtivo)
			be, err = s.obterBackend(res.Backend)
			if err == nil {
				w, avisosBe, err = be.Tecla(ctx, op)
			}
		}
	}
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}

	w = mesclarMetadados(w, res.RegistroAtivo)
	w.Nome = firstNonEmpty(w.Nome, nome)
	avisos := append(nonNilSlice(res.Avisos), avisosBe...)

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("teclas enviadas ao worker %s", w.Nome),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"teclas": norm,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

// Estado executa `orq worker estado <nome>`.
func (s *Servico) Estado(ctx context.Context, flagBackend string, ondaID int64, nome string, comFilhos bool) Resultado {
	if strings.TrimSpace(nome) == "" {
		return s.erroUso("nome do worker obrigatório", "use: orq worker estado <nome> [--filhos]")
	}

	res, errRes := s.resolver(ctx, flagBackend, nome, ondaID)
	if errRes != nil {
		return *errRes
	}
	alvo := nome
	if res.RegistroAtivo != nil && strings.TrimSpace(res.RegistroAtivo.IDNativo) != "" {
		alvo = res.RegistroAtivo.IDNativo
	}
	opEst := OpcoesEstado{Alvo: alvo, Vinculo: vinculoDe(nome, res.RegistroAtivo), ComFilhos: comFilhos}

	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}
	re, err := be.Estado(ctx, opEst)
	if err != nil && errors.Is(err, ErrSumiu) {
		if fbRes, ok := s.tentarFallbackCentral(ctx, res, nome, ondaID); ok {
			res = fbRes
			opEst.Alvo = fbRes.RegistroAtivo.IDNativo
			opEst.Vinculo = vinculoDe(nome, fbRes.RegistroAtivo)
			be, err = s.obterBackend(res.Backend)
			if err == nil {
				re, err = be.Estado(ctx, opEst)
			}
		}
	}
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}

	w := mesclarMetadados(re.Worker, res.RegistroAtivo)
	w.Nome = firstNonEmpty(w.Nome, nome)
	ociosoDesde := re.OciosoDesde
	if res.RegistroAtivo != nil && ociosoDesde == "" {
		ociosoDesde = res.RegistroAtivo.OciosoDesde
	}
	candidatoOcioso := ociosoDesde
	if w.Estado == EstadoIdle && candidatoOcioso == "" {
		candidatoOcioso = s.ts()
	}

	if s.Store != nil {
		upd := central.WorkerAtualizacao{
			OndaID:       ondaID,
			Nome:         w.Nome,
			Backend:      res.Backend,
			IDNativo:     w.ID,
			Sessao:       w.Sessao,
			Estado:       w.Estado,
			Evento:       "estado",
			AtualizadoEm: w.AtualizadoEm,
		}
		if w.Estado == EstadoIdle {
			// M1: envia o candidato apenas para preencher se ainda não houver ocioso_desde;
			// a Store preserva o primeiro instante gravado enquanto permanecer idle.
			upd.OciosoDesde = candidatoOcioso
		} else {
			upd.LimparOcioso = true
			ociosoDesde = ""
		}
		if atual, errUpd := s.Store.AtualizarWorker(ctx, upd); errUpd == nil {
			w = mesclarMetadados(w, &atual)
			if w.Estado == EstadoIdle && atual.OciosoDesde != "" {
				ociosoDesde = atual.OciosoDesde
			}
		}
	}
	if w.Estado == EstadoIdle && ociosoDesde == "" {
		ociosoDesde = candidatoOcioso
	}

	dados := map[string]any{}
	if comFilhos {
		filhos := re.Filhos
		if filhos == nil {
			filhos = []FilhoProcesso{}
		}
		dados["filhos"] = filhos
		dados["tem_filhos"] = re.TemFilhos
	}
	if ociosoDesde != "" {
		dados["ocioso_desde"] = ociosoDesde
	}
	avisos := append(nonNilSlice(res.Avisos), re.Avisos...)

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("worker %s está %s", w.Nome, w.Estado),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados:         dados,
			Avisos:        nonNilSlice(avisos),
			Erro:          nil,
		},
		ExitCode: ExitOK,
	}
}

// Ler executa `orq worker ler <nome>`.
func (s *Servico) Ler(ctx context.Context, flagBackend string, ondaID int64, nome string, op OpcoesLer) Resultado {
	if strings.TrimSpace(nome) == "" {
		return s.erroUso("nome do worker obrigatório", "use: orq worker ler <nome> [--fonte visivel|recente] [--linhas N]")
	}
	fonte := strings.ToLower(strings.TrimSpace(op.Fonte))
	if fonte == "" {
		fonte = "visivel"
	}
	if fonte != "visivel" && fonte != "recente" {
		return s.erroUso(fmt.Sprintf("fonte %q inválida", op.Fonte), "use --fonte visivel ou --fonte recente")
	}
	op.Fonte = fonte
	if fonte == "recente" && op.Linhas <= 0 {
		op.Linhas = 120
	}

	res, errRes := s.resolver(ctx, flagBackend, nome, ondaID)
	if errRes != nil {
		return *errRes
	}
	alvo := nome
	if res.RegistroAtivo != nil && strings.TrimSpace(res.RegistroAtivo.IDNativo) != "" {
		alvo = res.RegistroAtivo.IDNativo
	}
	op.Alvo = alvo
	op.Vinculo = vinculoDe(nome, res.RegistroAtivo)

	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}
	rl, err := be.Ler(ctx, op)
	if err != nil && errors.Is(err, ErrSumiu) {
		if fbRes, ok := s.tentarFallbackCentral(ctx, res, nome, ondaID); ok {
			res = fbRes
			op.Alvo = fbRes.RegistroAtivo.IDNativo
			op.Vinculo = vinculoDe(nome, fbRes.RegistroAtivo)
			be, err = s.obterBackend(res.Backend)
			if err == nil {
				rl, err = be.Ler(ctx, op)
			}
		}
	}
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}

	w := mesclarMetadados(rl.Worker, res.RegistroAtivo)
	w.Nome = firstNonEmpty(w.Nome, nome)
	avisos := append(nonNilSlice(res.Avisos), rl.Avisos...)

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("saída lida do worker %s (%s)", w.Nome, rl.Fonte),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"fonte":             rl.Fonte,
				"texto":             rl.Texto,
				"incompleto":        rl.Incompleto,
				"motivo_incompleto": rl.MotivoIncompleto,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

// Renomear executa `orq worker renomear <nome>`.
func (s *Servico) Renomear(ctx context.Context, flagBackend string, ondaID int64, nome string, op OpcoesRenomear) Resultado {
	if strings.TrimSpace(nome) == "" {
		return s.erroUso("nome do worker obrigatório", "use: orq worker renomear <nome> [--rotulo txt] [--label K=V]")
	}
	if strings.TrimSpace(op.Rotulo) == "" && len(op.Labels) == 0 {
		return s.erroUso("informe --rotulo ou ao menos um --label K=V", "use: orq worker renomear <nome> --rotulo <txt>")
	}

	res, errRes := s.resolver(ctx, flagBackend, nome, ondaID)
	if errRes != nil {
		return *errRes
	}
	alvo := nome
	if res.RegistroAtivo != nil && strings.TrimSpace(res.RegistroAtivo.IDNativo) != "" {
		alvo = res.RegistroAtivo.IDNativo
	}
	op.Alvo = alvo
	op.Vinculo = vinculoDe(nome, res.RegistroAtivo)

	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}
	rr, err := be.Renomear(ctx, op)
	if err != nil && errors.Is(err, ErrSumiu) {
		if fbRes, ok := s.tentarFallbackCentral(ctx, res, nome, ondaID); ok {
			res = fbRes
			op.Alvo = fbRes.RegistroAtivo.IDNativo
			op.Vinculo = vinculoDe(nome, fbRes.RegistroAtivo)
			be, err = s.obterBackend(res.Backend)
			if err == nil {
				rr, err = be.Renomear(ctx, op)
			}
		}
	}
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}

	w := mesclarMetadados(rr.Worker, res.RegistroAtivo)
	w.Nome = firstNonEmpty(w.Nome, nome)
	avisos := append(nonNilSlice(res.Avisos), rr.Avisos...)

	if s.Store != nil {
		if atual, errUpd := s.Store.AtualizarWorker(ctx, central.WorkerAtualizacao{
			OndaID:       ondaID,
			Nome:         w.Nome,
			Backend:      res.Backend,
			IDNativo:     w.ID,
			Rotulo:       strings.TrimSpace(op.Rotulo),
			Evento:       "renomear",
			AtualizadoEm: w.AtualizadoEm,
		}); errUpd == nil {
			w = mesclarMetadados(w, &atual)
		}
	}

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("worker %s atualizado", w.Nome),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"rotulo":          strings.TrimSpace(op.Rotulo),
				"layout_aplicado": rr.LayoutAplicado,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

// Fechar executa `orq worker fechar <nome>`.
func (s *Servico) Fechar(ctx context.Context, flagBackend string, ondaID int64, nome string, forcar bool) Resultado {
	if strings.TrimSpace(nome) == "" {
		return s.erroUso("nome do worker obrigatório", "use: orq worker fechar <nome> [--forcar]")
	}

	res, errRes := s.resolver(ctx, flagBackend, nome, ondaID)
	if errRes != nil {
		return *errRes
	}
	alvo := nome
	if res.RegistroAtivo != nil && strings.TrimSpace(res.RegistroAtivo.IDNativo) != "" {
		alvo = res.RegistroAtivo.IDNativo
	}
	op := OpcoesFechar{Alvo: alvo, Vinculo: vinculoDe(nome, res.RegistroAtivo), Forcar: forcar}

	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}
	rf, err := be.Fechar(ctx, op)
	if err != nil && errors.Is(err, ErrSumiu) {
		if fbRes, ok := s.tentarFallbackCentral(ctx, res, nome, ondaID); ok {
			res = fbRes
			op.Alvo = fbRes.RegistroAtivo.IDNativo
			op.Vinculo = vinculoDe(nome, fbRes.RegistroAtivo)
			be, err = s.obterBackend(res.Backend)
			if err == nil {
				rf, err = be.Fechar(ctx, op)
			}
		}
	}
	if err != nil {
		return s.erroParaResultado(res, nome, err)
	}

	w := mesclarMetadados(rf.Worker, res.RegistroAtivo)
	w.Nome = firstNonEmpty(w.Nome, nome)
	w.EncerradoEm = firstNonEmpty(rf.EncerradoEm, s.ts())
	var duracaoMs int64
	if w.IniciadoEm != "" {
		if tIni, err1 := time.Parse(time.RFC3339, w.IniciadoEm); err1 == nil {
			if tFim, err2 := time.Parse(time.RFC3339, w.EncerradoEm); err2 == nil && !tFim.Before(tIni) {
				duracaoMs = tFim.Sub(tIni).Milliseconds()
			}
		}
	}

	if s.Store != nil {
		inativo := false
		if atual, errUpd := s.Store.AtualizarWorker(ctx, central.WorkerAtualizacao{
			OndaID:       ondaID,
			Nome:         w.Nome,
			Backend:      res.Backend,
			IDNativo:     w.ID,
			Estado:       w.Estado,
			Ativo:        &inativo,
			Evento:       "fechar",
			EncerradoEm:  w.EncerradoEm,
			DuracaoMs:    duracaoMs,
			AtualizadoEm: w.EncerradoEm,
		}); errUpd == nil {
			w = mesclarMetadados(w, &atual)
			if atual.DuracaoMs > 0 {
				duracaoMs = atual.DuracaoMs
			}
		}
	}

	avisos := append(nonNilSlice(res.Avisos), rf.Avisos...)
	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("worker %s encerrado", w.Nome),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Worker:        &w,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"encerrado_em": w.EncerradoEm,
				"duracao_ms":   duracaoMs,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

// Listar executa `orq worker listar`.
func (s *Servico) Listar(ctx context.Context, flagBackend string, ondaID int64) Resultado {
	res, errRes := s.resolver(ctx, flagBackend, "", ondaID)
	if errRes != nil {
		return *errRes
	}
	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, "", err)
	}
	rl, err := be.Listar(ctx)
	if err != nil {
		return s.erroParaResultado(res, "", err)
	}
	lista := rl.Workers

	// S3: enriquecimento com metadados da Central e filtragem rigorosa por core/canal/onda/máquina.
	avisos := append(nonNilSlice(res.Avisos), rl.Avisos...)
	centralUsada := false
	if s.Store != nil {
		if regs, errL := s.Store.ListarWorkersAtivos(ctx, central.FiltroWorkers{OndaID: ondaID, Backend: res.Backend}); errL == nil {
			centralUsada = true
			porChave := make(map[string]central.WorkerSessao, len(regs))
			for _, r := range regs {
				if !registroCompativelComSessao(res.Backend, rl.CoreID, rl.CanalRuntime, r) {
					continue
				}
				if r.IDNativo != "" && r.Nome != "" {
					porChave[r.IDNativo+"|"+r.Nome] = r
				}
			}
			var filtrados []WorkerInfo
			for _, w := range lista {
				// Conflito explícito com o label local da onda: nunca inclui na onda filtrada nem mescla.
				if ondaID > 0 && w.Onda > 0 && w.Onda != ondaID {
					continue
				}
				// Cruzamento estrito por (id_nativo, nome) no mesmo core/canal (nunca casa terminal sem nome só pelo id).
				reg, ok := porChave[w.ID+"|"+w.Nome]
				if ok && w.Onda > 0 && reg.OndaID > 0 && w.Onda != reg.OndaID {
					ok = false
				}
				if ok {
					filtrados = append(filtrados, mesclarMetadados(w, &reg))
				} else if ondaID == 0 {
					filtrados = append(filtrados, w)
				} else if w.Onda == ondaID {
					filtrados = append(filtrados, w)
				}
			}
			lista = filtrados
		} else if ondaID > 0 {
			avisos = append(avisos, fmt.Sprintf("Central indisponível para filtrar onda %d (%v); usando labels locais", ondaID, errL))
		}
	}
	if ondaID > 0 && !centralUsada {
		// Sem Central disponível: filtra estritamente por label local `orq.onda` quando todos
		// os workers tiverem pertença comprovável; caso contrário falha fechado sem vazar outras ondas.
		var filtrados []WorkerInfo
		semComprovacao := 0
		for _, w := range lista {
			if w.Onda == ondaID {
				filtrados = append(filtrados, w)
			} else if w.Onda == 0 {
				semComprovacao++
			}
		}
		if semComprovacao > 0 {
			return Resultado{
				Envelope: Envelope{
					OK:            false,
					Sinal:         "erro_backend",
					Resumo:        fmt.Sprintf("não foi possível comprovar a pertença à onda %d com a Central indisponível", ondaID),
					Backend:       res.Backend,
					BackendOrigem: res.Origem,
					Timestamp:     s.ts(),
					Dados:         map[string]any{},
					Avisos:        nonNilSlice(avisos),
					Erro: &ErroDetalhes{
						Codigo:   "erro_backend",
						Mensagem: fmt.Sprintf("não foi possível filtrar workers pela onda %d sem a Central disponível (%d worker(s) sem label de onda)", ondaID, semComprovacao),
						Dica:     "restabeleça a conexão com a Central ou rode `orq worker listar` sem --onda",
					},
				},
				ExitCode: ExitErroBackend,
			}
		}
		lista = filtrados
	}
	if lista == nil {
		lista = []WorkerInfo{}
	}

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("%d worker(s) ativo(s) em %s", len(lista), res.Backend),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"workers": lista,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

// Capacidades executa `orq worker capacidades`.
func (s *Servico) Capacidades(ctx context.Context, flagBackend string, ondaID int64) Resultado {
	res, errRes := s.resolver(ctx, flagBackend, "", ondaID)
	if errRes != nil {
		return *errRes
	}
	be, err := s.obterBackend(res.Backend)
	if err != nil {
		return s.erroParaResultado(res, "", err)
	}
	capInfo, avisosBe, err := be.Capacidades(ctx)
	if err != nil {
		return s.erroParaResultado(res, "", err)
	}
	avisos := append(nonNilSlice(res.Avisos), avisosBe...)

	return Resultado{
		Envelope: Envelope{
			OK:            true,
			Sinal:         "ok",
			Resumo:        fmt.Sprintf("capacidades do backend %s (%s)", res.Backend, firstNonEmpty(capInfo.VersaoBackend, "versão desconhecida")),
			Backend:       res.Backend,
			BackendOrigem: res.Origem,
			Timestamp:     s.ts(),
			Dados: map[string]any{
				"garantia_sessao": capInfo.GarantiaSessao,
				"layout_visual":   capInfo.LayoutVisual,
				"filhos":          capInfo.Filhos,
				"teclas":          capInfo.Teclas,
				"versao_backend":  capInfo.VersaoBackend,
			},
			Avisos: nonNilSlice(avisos),
			Erro:   nil,
		},
		ExitCode: ExitOK,
	}
}

func (s *Servico) erroUso(msg, dica string) Resultado {
	return Resultado{
		Envelope: Envelope{
			OK:        false,
			Sinal:     "uso",
			Resumo:    msg,
			Timestamp: s.ts(),
			Dados:     map[string]any{},
			Avisos:    []string{},
			Erro: &ErroDetalhes{
				Codigo:   "uso",
				Mensagem: msg,
				Dica:     dica,
			},
		},
		ExitCode: ExitUso,
	}
}

func mesclarMetadados(w WorkerInfo, reg *central.WorkerSessao) WorkerInfo {
	if reg == nil {
		return w
	}
	w.Nome = firstNonEmpty(w.Nome, reg.Nome)
	w.ID = firstNonEmpty(w.ID, reg.IDNativo)
	w.Sessao = firstNonEmpty(w.Sessao, reg.Sessao)
	w.Harness = firstNonEmpty(w.Harness, reg.Harness)
	w.Modelo = firstNonEmpty(w.Modelo, reg.Modelo)
	w.Esforco = firstNonEmpty(w.Esforco, reg.Esforco)
	w.Papel = firstNonEmpty(w.Papel, reg.Papel)
	w.Alias = firstNonEmpty(w.Alias, reg.Alias)
	w.Familia = firstNonEmpty(w.Familia, reg.Familia)
	if w.Onda == 0 {
		w.Onda = reg.OndaID
	}
	w.US = firstNonEmpty(w.US, reg.US)
	if w.Rodada == 0 {
		w.Rodada = reg.Rodada
	}
	w.IniciadoEm = firstNonEmpty(w.IniciadoEm, reg.IniciadoEm)
	w.AtualizadoEm = firstNonEmpty(w.AtualizadoEm, reg.AtualizadoEm)
	w.EncerradoEm = firstNonEmpty(w.EncerradoEm, reg.EncerradoEm)
	return w
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// registroCompativelComSessao garante que um registro da Central só cruza com
// terminais listados no mesmo backend, core_id e canal/sessão (S3).
func registroCompativelComSessao(backend, coreID, canal string, r central.WorkerSessao) bool {
	switch backend {
	case BackendHC:
		if strings.TrimSpace(coreID) == "" || strings.TrimSpace(r.CoreID) == "" {
			return false
		}
		if strings.TrimSpace(r.CoreID) != strings.TrimSpace(coreID) {
			return false
		}
		if strings.TrimSpace(r.CanalRuntime) == "" || strings.TrimSpace(canal) == "" {
			return false
		}
		return normalizarCanalHC(r.CanalRuntime) == normalizarCanalHC(canal)
	case BackendHerdr:
		// R3 Sério 2: igualdade estrita dos canais normalizados; "" é a sessão padrão
		// (CanalPadraoHerdr), nunca um curinga para sessão nomeada, nem vice-versa.
		return normalizarCanalHerdr(r.CanalRuntime) == normalizarCanalHerdr(canal)
	default:
		return false
	}
}
