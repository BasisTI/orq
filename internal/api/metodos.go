package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// Os métodos do Cliente: cada um manda os argumentos na ordem da assinatura.

func um[T any](ctx context.Context, c *Cliente, metodo string, args ...any) (T, error) {
	var v T
	if err := c.chamar(ctx, metodo, []any{&v}, args...); err != nil {
		var zero T
		return zero, err
	}
	return v, nil
}

func dois[T, U any](ctx context.Context, c *Cliente, metodo string, args ...any) (T, U, error) {
	var v T
	var u U
	if err := c.chamar(ctx, metodo, []any{&v, &u}, args...); err != nil {
		var zt T
		var zu U
		return zt, zu, err
	}
	return v, u, nil
}

func (c *Cliente) nenhum(ctx context.Context, metodo string, args ...any) error {
	return c.chamar(ctx, metodo, nil, args...)
}

func (c *Cliente) RegistrarCoord(ctx context.Context, r central.Registro) (central.Coordenador, error) {
	return um[central.Coordenador](ctx, c, "RegistrarCoord", r)
}

func (c *Cliente) ResolverCoord(ctx context.Context, r central.Resolucao) (central.Coordenador, error) {
	return um[central.Coordenador](ctx, c, "ResolverCoord", r)
}

func (c *Cliente) ListarCoords(ctx context.Context) ([]central.Coordenador, error) {
	return um[[]central.Coordenador](ctx, c, "ListarCoords")
}

func (c *Cliente) ConsultarVinculoInstancia(ctx context.Context, id int64) (*central.VinculoInstancia, error) {
	return um[*central.VinculoInstancia](ctx, c, "ConsultarVinculoInstancia", id)
}

func (c *Cliente) CriarOnda(ctx context.Context, coord central.Coordenador, n central.NovaOnda) (central.Onda, error) {
	return um[central.Onda](ctx, c, "CriarOnda", coord, n)
}

func (c *Cliente) AdicionarUS(ctx context.Context, coord *central.Coordenador, id int64, n central.NovaAdicao) (central.Onda, error) {
	return um[central.Onda](ctx, c, "AdicionarUS", coord, id, n)
}

func (c *Cliente) VerOnda(ctx context.Context, id int64) (central.Onda, error) {
	return um[central.Onda](ctx, c, "VerOnda", id)
}

func (c *Cliente) OndaAberta(ctx context.Context, coord string) (central.Onda, error) {
	return um[central.Onda](ctx, c, "OndaAberta", coord)
}

func (c *Cliente) ListarOndas(ctx context.Context, f central.FiltroOndas) ([]central.Onda, error) {
	return um[[]central.Onda](ctx, c, "ListarOndas", f)
}

func (c *Cliente) EncerrarOnda(ctx context.Context, coord string, id int64) (central.Onda, error) {
	return um[central.Onda](ctx, c, "EncerrarOnda", coord, id)
}

func (c *Cliente) EncerrarOndaSePronta(ctx context.Context, coord string, id int64) (bool, error) {
	return um[bool](ctx, c, "EncerrarOndaSePronta", coord, id)
}

func (c *Cliente) ProximaUS(ctx context.Context, id int64) (central.Proxima, error) {
	return um[central.Proxima](ctx, c, "ProximaUS", id)
}

func (c *Cliente) RegistrarClassificacao(ctx context.Context, coord *central.Coordenador, u refs.US, p central.PedidoClassificacao) (central.ClassificacaoCiclo, error) {
	return um[central.ClassificacaoCiclo](ctx, c, "RegistrarClassificacao", coord, u, p)
}

func (c *Cliente) ConsultarContexto(ctx context.Context, coord *central.Coordenador, f central.FiltroContexto) (central.ContextoOnda, error) {
	return um[central.ContextoOnda](ctx, c, "ConsultarContexto", coord, f)
}

func (c *Cliente) PanesEsperados(ctx context.Context) ([]central.PaneEsperado, error) {
	return um[[]central.PaneEsperado](ctx, c, "PanesEsperados")
}

func (c *Cliente) PaneEsperadoDe(ctx context.Context, coord string) (*central.PaneEsperado, error) {
	return um[*central.PaneEsperado](ctx, c, "PaneEsperadoDe", coord)
}

func (c *Cliente) AtualizarStatus(ctx context.Context, coord *central.Coordenador, ref refs.US, m central.MudancaStatus) (central.US, bool, error) {
	return dois[central.US, bool](ctx, c, "AtualizarStatus", coord, ref, m)
}

func (c *Cliente) DefinirEspera(ctx context.Context, coord *central.Coordenador, ref refs.US, motivo *string) (central.US, bool, error) {
	return dois[central.US, bool](ctx, c, "DefinirEspera", coord, ref, motivo)
}

func (c *Cliente) RegistrarRevisao(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovaRevisao) (central.ResultadoRegistroRevisao, error) {
	return um[central.ResultadoRegistroRevisao](ctx, c, "RegistrarRevisao", coord, ref, n)
}

func (c *Cliente) RegistrarTelemetria(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovoEventoTelemetria) (central.ResultadoTelemetria, error) {
	return um[central.ResultadoTelemetria](ctx, c, "RegistrarTelemetria", coord, ref, n)
}

func (c *Cliente) ConsultarMetricas(ctx context.Context, coord *central.Coordenador, f central.FiltroMetricas) (central.RelatorioMetricas, error) {
	return um[central.RelatorioMetricas](ctx, c, "ConsultarMetricas", coord, f)
}

func (c *Cliente) RegistrarConsumo(ctx context.Context, coord *central.Coordenador, ondaID int64, lote central.LoteConsumo) (central.ResultadoRegistroConsumo, error) {
	return um[central.ResultadoRegistroConsumo](ctx, c, "RegistrarConsumo", coord, ondaID, lote)
}

func (c *Cliente) ConsultarConsumo(ctx context.Context, coord *central.Coordenador, f central.FiltroConsumo) (central.RelatorioConsumo, error) {
	return um[central.RelatorioConsumo](ctx, c, "ConsultarConsumo", coord, f)
}

func (c *Cliente) AdicionarMR(ctx context.Context, coord *central.Coordenador, ref refs.US, rawURL string) (central.MR, bool, error) {
	return dois[central.MR, bool](ctx, c, "AdicionarMR", coord, ref, rawURL)
}

func (c *Cliente) RemoverMR(ctx context.Context, coord *central.Coordenador, ref refs.US, rawURL string) (central.MR, error) {
	return um[central.MR](ctx, c, "RemoverMR", coord, ref, rawURL)
}

func (c *Cliente) DefinirPrecondicaoMR(ctx context.Context, coord *central.Coordenador, ref refs.US, rawURL, texto string) (central.MR, error) {
	return um[central.MR](ctx, c, "DefinirPrecondicaoMR", coord, ref, rawURL, texto)
}

func (c *Cliente) LocalizarUS(ctx context.Context, coord *central.Coordenador, ref refs.US) (central.Localizacao, central.US, error) {
	return dois[central.Localizacao, central.US](ctx, c, "LocalizarUS", coord, ref)
}

func (c *Cliente) AbrirPendencia(ctx context.Context, coord *central.Coordenador, ref refs.US, tipo, texto, pane string) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "AbrirPendencia", coord, ref, tipo, texto, pane)
}

func (c *Cliente) AbrirValidacao(ctx context.Context, coord *central.Coordenador, ref refs.US, sha, pane string) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "AbrirValidacao", coord, ref, sha, pane)
}

func (c *Cliente) ResponderPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend, r central.Resposta) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "ResponderPendencia", coord, p, r)
}

func (c *Cliente) ResolverPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend, resposta string) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "ResolverPendencia", coord, p, resposta)
}

func (c *Cliente) ListarPendencias(ctx context.Context, f central.FiltroPendencias) ([]central.Pendencia, error) {
	return um[[]central.Pendencia](ctx, c, "ListarPendencias", f)
}

func (c *Cliente) VerPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "VerPendencia", coord, p)
}

func (c *Cliente) HistoricoRespostas(ctx context.Context, p refs.Pend) ([]central.RespostaRegistrada, error) {
	return um[[]central.RespostaRegistrada](ctx, c, "HistoricoRespostas", p)
}

func (c *Cliente) RegistrarPendencia(ctx context.Context, n central.NovaPendencia) (central.ResultadoRegistro, error) {
	return um[central.ResultadoRegistro](ctx, c, "RegistrarPendencia", n)
}

func (c *Cliente) PendenciasImportadas(ctx context.Context) (map[central.ChaveSlug]central.Importada, error) {
	return um[map[central.ChaveSlug]central.Importada](ctx, c, "PendenciasImportadas")
}

func (c *Cliente) ConferirArquivoPendencia(ctx context.Context, u refs.US, slug, arquivo, hash string) (bool, error) {
	return um[bool](ctx, c, "ConferirArquivoPendencia", u, slug, arquivo, hash)
}

func (c *Cliente) AvisosPendentes(ctx context.Context) ([]central.Aviso, error) {
	return um[[]central.Aviso](ctx, c, "AvisosPendentes")
}

func (c *Cliente) AvisosIncertosParaReconciliar(ctx context.Context) ([]central.Aviso, error) {
	return um[[]central.Aviso](ctx, c, "AvisosIncertosParaReconciliar")
}

func (c *Cliente) MarcarAvisada(ctx context.Context, a central.Aviso) error {
	return c.nenhum(ctx, "MarcarAvisada", a)
}

func (c *Cliente) RegistrarFalhaAviso(ctx context.Context, a central.Aviso, motivo string) error {
	return c.nenhum(ctx, "RegistrarFalhaAviso", a, motivo)
}

func (c *Cliente) VerMensagem(ctx context.Context, id int64) (central.Mensagem, error) {
	return um[central.Mensagem](ctx, c, "VerMensagem", id)
}

func (c *Cliente) ListarMensagens(ctx context.Context, f central.FiltroMensagens) ([]central.Mensagem, error) {
	return um[[]central.Mensagem](ctx, c, "ListarMensagens", f)
}

func (c *Cliente) ResponderMensagem(ctx context.Context, coord *central.Coordenador, id int64, texto string) (central.Mensagem, error) {
	return um[central.Mensagem](ctx, c, "ResponderMensagem", coord, id, texto)
}

func (c *Cliente) MensagensParaAvisar(ctx context.Context) ([]central.AvisoMensagem, error) {
	return um[[]central.AvisoMensagem](ctx, c, "MensagensParaAvisar")
}

func (c *Cliente) MarcarMensagemAvisada(ctx context.Context, id int64) error {
	return c.nenhum(ctx, "MarcarMensagemAvisada", id)
}

func (c *Cliente) RegistrarFalhaAvisoMensagem(ctx context.Context, id int64, motivo string) error {
	return c.nenhum(ctx, "RegistrarFalhaAvisoMensagem", id, motivo)
}

func (c *Cliente) RegistrarSpec(ctx context.Context, coord *central.Coordenador, ref refs.US, caminho, rawMR string, substituir bool) (central.ResultadoSpec, error) {
	return um[central.ResultadoSpec](ctx, c, "RegistrarSpec", coord, ref, caminho, rawMR, substituir)
}

func (c *Cliente) LerSpec(ctx context.Context, coord *central.Coordenador, ref refs.US) (*central.SpecUS, error) {
	return um[*central.SpecUS](ctx, c, "LerSpec", coord, ref)
}

func (c *Cliente) SpecDaUS(ctx context.Context, u refs.US) (*central.SpecUS, error) {
	return um[*central.SpecUS](ctx, c, "SpecDaUS", u)
}

func (c *Cliente) SpecsParaConferir(ctx context.Context) ([]central.SpecParaConferir, error) {
	return um[[]central.SpecParaConferir](ctx, c, "SpecsParaConferir")
}

func (c *Cliente) GravarConferenciaSpec(ctx context.Context, u refs.US, valor *central.ConferenciaSpec, erro *central.Erro) error {
	return c.nenhum(ctx, "GravarConferenciaSpec", u, valor, erro)
}

func (c *Cliente) SpecsParaLer(ctx context.Context) ([]central.SpecParaLer, error) {
	return um[[]central.SpecParaLer](ctx, c, "SpecsParaLer")
}

func (c *Cliente) GravarVersaoSpec(ctx context.Context, u refs.US, caminho, mrURL, sha string, atual bool, arquivos []central.ArquivoSpec) error {
	return c.nenhum(ctx, "GravarVersaoSpec", u, caminho, mrURL, sha, atual, arquivos)
}

func (c *Cliente) MarcarLeituraSpec(ctx context.Context, u refs.US, sha string) error {
	return c.nenhum(ctx, "MarcarLeituraSpec", u, sha)
}

func (c *Cliente) GravarErroLeituraSpec(ctx context.Context, u refs.US, erro central.Erro) error {
	return c.nenhum(ctx, "GravarErroLeituraSpec", u, erro)
}

func (c *Cliente) GerarLink(ctx context.Context, coord *central.Coordenador, ref refs.US, rotulo string, validade time.Duration) (central.LinkGerado, error) {
	return um[central.LinkGerado](ctx, c, "GerarLink", coord, ref, rotulo, validade)
}

func (c *Cliente) ListarLinks(ctx context.Context, coord *central.Coordenador, ref refs.US) ([]central.LinkSpec, error) {
	return um[[]central.LinkSpec](ctx, c, "ListarLinks", coord, ref)
}

func (c *Cliente) RevogarLink(ctx context.Context, coord *central.Coordenador, ref refs.US, id int64) (central.LinkSpec, error) {
	return um[central.LinkSpec](ctx, c, "RevogarLink", coord, ref, id)
}

func (c *Cliente) LerCache(ctx context.Context, fonte string) (map[string]central.Cache, error) {
	m, err := um[map[string]central.Cache](ctx, c, "LerCache", fonte)
	for k, v := range m {
		// "sem valor" é nil na store, e o JSON o traz como o literal null.
		if string(v.Valor) == "null" {
			v.Valor = nil
			m[k] = v
		}
	}
	return m, err
}

func (c *Cliente) GravarCache(ctx context.Context, fonte, chave string, valor any, erro *central.Erro) error {
	return c.nenhum(ctx, "GravarCache", fonte, chave, valor, erro)
}

func (c *Cliente) GravarMR(ctx context.Context, url string, valor central.ValorMR, erro *central.Erro) error {
	return c.nenhum(ctx, "GravarMR", url, valor, erro)
}

func (c *Cliente) ReconciliarMRsOnda(ctx context.Context, ondaID int64, urls []string) error {
	return c.nenhum(ctx, "ReconciliarMRsOnda", ondaID, urls)
}

func (c *Cliente) Suspender(ctx context.Context, ferramenta string, e central.Erro) error {
	return c.nenhum(ctx, "Suspender", ferramenta, e)
}

func (c *Cliente) Retomar(ctx context.Context, ferramenta string) error {
	return c.nenhum(ctx, "Retomar", ferramenta)
}

func (c *Cliente) Suspensoes(ctx context.Context) (map[string]central.Erro, error) {
	return um[map[string]central.Erro](ctx, c, "Suspensoes")
}

func (c *Cliente) TokensPublicados(ctx context.Context) ([]central.Token, error) {
	return um[[]central.Token](ctx, c, "TokensPublicados")
}

func (c *Cliente) MarcarToken(ctx context.Context, t central.Token) error {
	return c.nenhum(ctx, "MarcarToken", t)
}

func (c *Cliente) DesmarcarToken(ctx context.Context, t central.Token) error {
	return c.nenhum(ctx, "DesmarcarToken", t)
}

func (c *Cliente) LerSessaoHerdr(ctx context.Context) (*central.SessaoHerdr, *central.Erro, error) {
	return dois[*central.SessaoHerdr, *central.Erro](ctx, c, "LerSessaoHerdr")
}

// ReferenciaPane devolve o próprio id quando o servidor não responde, como a store quando não
// conhece o pane.
func (c *Cliente) ReferenciaPane(ctx context.Context, id string) string {
	r, err := um[string](ctx, c, "ReferenciaPane", id)
	if err != nil || r == "" {
		return id
	}
	return r
}

func (c *Cliente) Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	return um[central.Snapshot](ctx, c, "Snapshot", incluirEncerradas)
}

func (c *Cliente) SnapshotProprio(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error) {
	return um[central.Snapshot](ctx, c, "SnapshotProprio", incluirEncerradas)
}

func (c *Cliente) ConferirOperacao(ctx context.Context, ondaID int64) error {
	return c.nenhum(ctx, "ConferirOperacao", ondaID)
}

func (c *Cliente) Diario(ctx context.Context, coord *central.Coordenador, f central.FiltroDiario) ([]central.Evento, error) {
	return um[[]central.Evento](ctx, c, "Diario", coord, f)
}

func (c *Cliente) RegistrarExternos(ctx context.Context, coord *central.Coordenador, u refs.US, es []central.EventoExterno) error {
	return c.nenhum(ctx, "RegistrarExternos", coord, u, es)
}

func (c *Cliente) RegistrarExternosOnda(ctx context.Context, ondaID int64, es []central.EventoExterno) error {
	return c.nenhum(ctx, "RegistrarExternosOnda", ondaID, es)
}

func (c *Cliente) ConferirEscrita(ctx context.Context) error {
	return c.nenhum(ctx, "ConferirEscrita")
}

// EsperarAcoes é o canal do daemon: pede o que apareceu no diário depois de desde e, sem nada,
// o servidor segura o pedido por até espera. Com desde zero (ou à frente do banco) volta na hora
// pedindo tudo, que é como a máquina recebe o que ficou guardado enquanto estava fora.
func (c *Cliente) EsperarAcoes(ctx context.Context, desde int64, espera time.Duration) (central.Acoes, error) {
	var a central.Acoes
	espera = min(max(espera, 0), EsperaMaxima)
	dados, err := c.enviar(ctx, RotaAcoes, map[string]int64{"desde": desde, "espera_ms": espera.Milliseconds()}, false, espera+c.prazo)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(dados, &a); err != nil {
		return central.Acoes{}, c.semResposta(fmt.Errorf("ações que não se entendem: %v", err), false)
	}
	return a, nil
}

func (c *Cliente) PulsarMaquina(ctx context.Context) (central.Pulso, error) {
	return um[central.Pulso](ctx, c, "PulsarMaquina")
}

func (c *Cliente) ListarMaquinas(ctx context.Context) ([]central.Maquina, error) {
	return um[[]central.Maquina](ctx, c, "ListarMaquinas")
}

func (c *Cliente) RenomearMaquina(ctx context.Context, id int64, nome string) (central.Maquina, error) {
	return um[central.Maquina](ctx, c, "RenomearMaquina", id, nome)
}

func (c *Cliente) ReservarCapacidade(ctx context.Context, coord *central.Coordenador, p central.PedidoReserva) (central.Reserva, error) {
	return um[central.Reserva](ctx, c, "ReservarCapacidade", coord, p)
}

func (c *Cliente) RenovarReserva(ctx context.Context, coord *central.Coordenador, p central.PedidoRenovacao) (central.Reserva, error) {
	return um[central.Reserva](ctx, c, "RenovarReserva", coord, p)
}

func (c *Cliente) LiberarReserva(ctx context.Context, coord *central.Coordenador, p central.PedidoLiberacao) (central.Reserva, error) {
	return um[central.Reserva](ctx, c, "LiberarReserva", coord, p)
}

func (c *Cliente) ConferirReserva(ctx context.Context, id int64, dono string, geracao int64) (central.Reserva, error) {
	return um[central.Reserva](ctx, c, "ConferirReserva", id, dono, geracao)
}

func (c *Cliente) ListarReservas(ctx context.Context, f central.FiltroReservas) ([]central.Reserva, error) {
	return um[[]central.Reserva](ctx, c, "ListarReservas", f)
}

func (c *Cliente) CapacidadeMaquina(ctx context.Context, maquinaID int64) (central.Capacidade, error) {
	return um[central.Capacidade](ctx, c, "CapacidadeMaquina", maquinaID)
}

func (c *Cliente) DefinirCapacidadeMaquina(ctx context.Context, maquinaID int64, lim central.LimitesCapacidade) (central.Capacidade, error) {
	return um[central.Capacidade](ctx, c, "DefinirCapacidadeMaquina", maquinaID, lim)
}

func (c *Cliente) RegistrarDespacho(ctx context.Context, coord *central.Coordenador, reservaID int64, ct central.ContratoDespacho, alvo central.AlvoDespacho) (central.ControleDespacho, error) {
	return um[central.ControleDespacho](ctx, c, "RegistrarDespacho", coord, reservaID, ct, alvo)
}

func (c *Cliente) RegistrarConferenciaDespacho(ctx context.Context, coord *central.Coordenador, reservaID int64, ct central.ContratoDespacho, obs central.IdentidadeObservada) (central.ResultadoConferenciaModelo, error) {
	return um[central.ResultadoConferenciaModelo](ctx, c, "RegistrarConferenciaDespacho", coord, reservaID, ct, obs)
}

func (c *Cliente) SolicitarRetomada(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoRetomada) (central.ResultadoRetomada, error) {
	return um[central.ResultadoRetomada](ctx, c, "SolicitarRetomada", coord, ref, p)
}

func (c *Cliente) AtualizarRetomada(ctx context.Context, coord *central.Coordenador, ref refs.US, u central.AtualizacaoRetomada) (central.RetomadaTentativa, error) {
	return um[central.RetomadaTentativa](ctx, c, "AtualizarRetomada", coord, ref, u)
}

func (c *Cliente) ListarRetomadas(ctx context.Context, coord *central.Coordenador, f central.FiltroRetomadas) ([]central.RetomadaTentativa, error) {
	return um[[]central.RetomadaTentativa](ctx, c, "ListarRetomadas", coord, f)
}

func (c *Cliente) RegistrarIntervencaoDespacho(ctx context.Context, coord *central.Coordenador, p central.NovaIntervencaoDespacho) (central.ResultadoIntervencaoDespacho, error) {
	return um[central.ResultadoIntervencaoDespacho](ctx, c, "RegistrarIntervencaoDespacho", coord, p)
}

func (c *Cliente) AprovarPR(ctx context.Context, coord *central.Coordenador, ref refs.US, a central.AprovacaoPR) (central.PRAprovada, error) {
	return um[central.PRAprovada](ctx, c, "AprovarPR", coord, ref, a)
}

func (c *Cliente) RegistrarAchadoRevisao(ctx context.Context, coord *central.Coordenador, ref refs.US, n central.NovoAchadoRevisao) (central.ResultadoAchadoRevisao, error) {
	return um[central.ResultadoAchadoRevisao](ctx, c, "RegistrarAchadoRevisao", coord, ref, n)
}

func (c *Cliente) RegistrarDecisaoClasse(ctx context.Context, coord *central.Coordenador, ref refs.US, d central.DecisaoClasse) (central.RevisaoClasseDecisao, error) {
	return um[central.RevisaoClasseDecisao](ctx, c, "RegistrarDecisaoClasse", coord, ref, d)
}

func (c *Cliente) ConsultarRecorrencia(ctx context.Context, coord *central.Coordenador, f central.FiltroRecorrencia) (central.RelatorioRecorrencia, error) {
	return um[central.RelatorioRecorrencia](ctx, c, "ConsultarRecorrencia", coord, f)
}

func (c *Cliente) AssinarCI(ctx context.Context, coord *central.Coordenador, a central.AssinaturaCI) (central.AssinaturaCI, error) {
	return um[central.AssinaturaCI](ctx, c, "AssinarCI", coord, a)
}

func (c *Cliente) CancelarAssinaturaCI(ctx context.Context, coord *central.Coordenador, forja, instancia, projeto string, mrIID int, assinante string) error {
	return c.nenhum(ctx, "CancelarAssinaturaCI", coord, forja, instancia, projeto, mrIID, assinante)
}

func (c *Cliente) ListarAssinaturasCI(ctx context.Context, f central.FiltroAssinaturasCI) ([]central.AssinaturaCI, error) {
	return um[[]central.AssinaturaCI](ctx, c, "ListarAssinaturasCI", f)
}

func (c *Cliente) RegistrarObservacaoCI(ctx context.Context, obs central.ObservacaoCI) (central.ObservacaoCI, error) {
	return um[central.ObservacaoCI](ctx, c, "RegistrarObservacaoCI", obs)
}

func (c *Cliente) RegistrarSinalCI(ctx context.Context, s central.SinalCI) (central.SinalCI, bool, error) {
	return dois[central.SinalCI, bool](ctx, c, "RegistrarSinalCI", s)
}

func (c *Cliente) AvisosCIPendentes(ctx context.Context) ([]central.AvisoCI, error) {
	return um[[]central.AvisoCI](ctx, c, "AvisosCIPendentes")
}

func (c *Cliente) AvisosCIIncertosParaReconciliar(ctx context.Context) ([]central.AvisoCI, error) {
	return um[[]central.AvisoCI](ctx, c, "AvisosCIIncertosParaReconciliar")
}

func (c *Cliente) ReservarAvisosCI(ctx context.Context, emissor string, itens []central.ChaveAvisoCI) ([]central.ChaveAvisoCI, error) {
	return um[[]central.ChaveAvisoCI](ctx, c, "ReservarAvisosCI", emissor, itens)
}

func (c *Cliente) ConfirmarEntregaAvisoCI(ctx context.Context, emissor string, it central.ChaveAvisoCI, status, motivo string) error {
	return c.nenhum(ctx, "ConfirmarEntregaAvisoCI", emissor, it, status, motivo)
}

func (c *Cliente) MarcarAvisoCIEntregue(ctx context.Context, sinalID int64, assinante string) error {
	return c.nenhum(ctx, "MarcarAvisoCIEntregue", sinalID, assinante)
}

func (c *Cliente) RegistrarFalhaAvisoCI(ctx context.Context, sinalID int64, assinante, motivo string) error {
	return c.nenhum(ctx, "RegistrarFalhaAvisoCI", sinalID, assinante, motivo)
}

func (c *Cliente) ListarSinaisCI(ctx context.Context, f central.FiltroSinaisCI) ([]central.SinalCI, error) {
	return um[[]central.SinalCI](ctx, c, "ListarSinaisCI", f)
}

func (c *Cliente) RegistrarChecksCI(ctx context.Context, obs central.ObservacaoCI, checks []central.CheckCI) error {
	return c.nenhum(ctx, "RegistrarChecksCI", obs, checks)
}

func (c *Cliente) ListarChecksCI(ctx context.Context, f central.FiltroSinaisCI) ([]central.CheckCI, error) {
	return um[[]central.CheckCI](ctx, c, "ListarChecksCI", f)
}

func (c *Cliente) ConsultarMetricasCI(ctx context.Context, f central.FiltroMetricasCI) (central.RelatorioMetricasCI, error) {
	return um[central.RelatorioMetricasCI](ctx, c, "ConsultarMetricasCI", f)
}

func (c *Cliente) AbrirDecisaoReenvio(ctx context.Context, coord *central.Coordenador, ref refs.US, id int64) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "AbrirDecisaoReenvio", coord, ref, id)
}

func (c *Cliente) ResponderItensPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend, req central.PedidoRespostaItens) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "ResponderItensPendencia", coord, p, req)
}

func (c *Cliente) MarcarAvisadas(ctx context.Context, avisos []central.Aviso) error {
	return c.nenhum(ctx, "MarcarAvisadas", avisos)
}

func (c *Cliente) ReservarAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega) ([]central.ChaveAvisoEntrega, error) {
	return um[[]central.ChaveAvisoEntrega](ctx, c, "ReservarAvisos", emissor, itens)
}

func (c *Cliente) ConfirmarEntregaAvisos(ctx context.Context, emissor string, itens []central.ChaveAvisoEntrega, status, motivo string) error {
	return c.nenhum(ctx, "ConfirmarEntregaAvisos", emissor, itens, status, motivo)
}

func (c *Cliente) ConsumirAviso(ctx context.Context, it central.ChaveAvisoEntrega, por string) error {
	return c.nenhum(ctx, "ConsumirAviso", it, por)
}

func (c *Cliente) ListarAvisosEntrega(ctx context.Context, ref *refs.US, status string) ([]central.AvisoEntrega, error) {
	return um[[]central.AvisoEntrega](ctx, c, "ListarAvisosEntrega", ref, status)
}

func (c *Cliente) RegistrarRedesenhoTecnico(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.RedesenhoTecnico) (central.ResultadoRedesenhoTecnico, error) {
	return um[central.ResultadoRedesenhoTecnico](ctx, c, "RegistrarRedesenhoTecnico", coord, ref, p)
}

func (c *Cliente) RegistrarEscaladaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.EscaladaTecnica) ([]central.RevisaoClasseDecisao, error) {
	return um[[]central.RevisaoClasseDecisao](ctx, c, "RegistrarEscaladaTecnica", coord, ref, p)
}

func (c *Cliente) ReconciliarClassesTecnicas(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoReconciliacaoTecnica) (central.ResultadoReconciliacaoTecnica, error) {
	return um[central.ResultadoReconciliacaoTecnica](ctx, c, "ReconciliarClassesTecnicas", coord, ref, p)
}

func (c *Cliente) AuditarLegadaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.AuditoriaLegada) (central.RevisaoClasseDecisao, error) {
	return um[central.RevisaoClasseDecisao](ctx, c, "AuditarLegadaTecnica", coord, ref, p)
}

func (c *Cliente) PlanejarDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoPlanoDespacho) (central.PlanoDespacho, error) {
	return um[central.PlanoDespacho](ctx, c, "PlanejarDespacho", coord, ref, p)
}

func (c *Cliente) IniciarDespachoExecucao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoIniciarDespacho) (central.ResultadoDespachoExecucao, error) {
	return um[central.ResultadoDespachoExecucao](ctx, c, "IniciarDespachoExecucao", coord, ref, p)
}

func (c *Cliente) ReivindicarEfeitoDespacho(ctx context.Context, coord *central.Coordenador, p central.PedidoEfeitoDespacho) (central.EfeitoDespachoLock, error) {
	return um[central.EfeitoDespachoLock](ctx, c, "ReivindicarEfeitoDespacho", coord, p)
}

func (c *Cliente) ConcluirEfeitoDespacho(ctx context.Context, coord *central.Coordenador, p central.PedidoEfeitoDespacho) (central.EfeitoDespachoLock, error) {
	return um[central.EfeitoDespachoLock](ctx, c, "ConcluirEfeitoDespacho", coord, p)
}

func (c *Cliente) VincularDestinoDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoVinculoDestinoDespacho) (central.DespachoExecucao, error) {
	return um[central.DespachoExecucao](ctx, c, "VincularDestinoDespacho", coord, ref, p)
}

func (c *Cliente) AtualizarDespachoExecucao(ctx context.Context, coord *central.Coordenador, ref refs.US, a central.AtualizacaoDespachoExecucao) (central.DespachoExecucao, error) {
	return um[central.DespachoExecucao](ctx, c, "AtualizarDespachoExecucao", coord, ref, a)
}

func (c *Cliente) ReivindicarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEnvioDespacho) (central.ResultadoEnvioDespacho, error) {
	return um[central.ResultadoEnvioDespacho](ctx, c, "ReivindicarEnvioDespacho", coord, ref, p)
}

func (c *Cliente) CapacidadesDespacho(ctx context.Context) (central.CapacidadesDespacho, error) {
	return um[central.CapacidadesDespacho](ctx, c, "CapacidadesDespacho")
}

func (c *Cliente) ConfirmarEnvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoConfirmacaoEnvioDespacho) (central.DespachoExecucao, error) {
	return um[central.DespachoExecucao](ctx, c, "ConfirmarEnvioDespacho", coord, ref, p)
}

func (c *Cliente) AbrirDecisaoReenvioDespacho(ctx context.Context, coord *central.Coordenador, ref refs.US, despachoID int64) (central.Pendencia, error) {
	return um[central.Pendencia](ctx, c, "AbrirDecisaoReenvioDespacho", coord, ref, despachoID)
}

func (c *Cliente) ConsultarDespachoExecucao(ctx context.Context, coord *central.Coordenador, f central.FiltroDespachoExecucao) ([]central.DespachoExecucao, error) {
	return um[[]central.DespachoExecucao](ctx, c, "ConsultarDespachoExecucao", coord, f)
}

func (c *Cliente) PlanejarTransicao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoPlanoTransicao) (central.PlanoTransicao, error) {
	return um[central.PlanoTransicao](ctx, c, "PlanejarTransicao", coord, ref, p)
}

func (c *Cliente) IniciarTransicao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoIniciarTransicao) (central.ResultadoTransicao, error) {
	return um[central.ResultadoTransicao](ctx, c, "IniciarTransicao", coord, ref, p)
}

func (c *Cliente) AtualizarTransicao(ctx context.Context, coord *central.Coordenador, ref refs.US, a central.AtualizacaoTransicao) (central.TransicaoExecucao, error) {
	return um[central.TransicaoExecucao](ctx, c, "AtualizarTransicao", coord, ref, a)
}

func (c *Cliente) ConsultarTransicaoExecucao(ctx context.Context, coord *central.Coordenador, f central.FiltroTransicaoExecucao) ([]central.TransicaoExecucao, error) {
	return um[[]central.TransicaoExecucao](ctx, c, "ConsultarTransicaoExecucao", coord, f)
}

func (c *Cliente) AvaliarVigilancia(ctx context.Context, ondaID int64) error {
	return c.nenhum(ctx, "AvaliarVigilancia", ondaID)
}
func (c *Cliente) ConsultarVigilancia(ctx context.Context, ondaID int64, us *refs.US) ([]central.DiagnosticoVigilancia, error) {
	return um[[]central.DiagnosticoVigilancia](ctx, c, "ConsultarVigilancia", ondaID, us)
}
func (c *Cliente) RegistrarEntregaVencida(ctx context.Context, obs central.ObservacaoLocalAcompanhamento) error {
	return c.nenhum(ctx, "RegistrarEntregaVencida", obs)
}

func (c *Cliente) RegistrarObservacaoAcompanhamento(ctx context.Context, obs central.ObservacaoLocalAcompanhamento) (central.EventoAcompanhamento, bool, error) {
	return dois[central.EventoAcompanhamento, bool](ctx, c, "RegistrarObservacaoAcompanhamento", obs)
}

func (c *Cliente) SalvarEstadoObservacaoAcompanhamento(ctx context.Context, st central.EstadoObservacaoLocal) error {
	return c.nenhum(ctx, "SalvarEstadoObservacaoAcompanhamento", st)
}

func (c *Cliente) ListarEstadosObservacaoAcompanhamento(ctx context.Context, ondaID int64) ([]central.EstadoObservacaoLocal, error) {
	return um[[]central.EstadoObservacaoLocal](ctx, c, "ListarEstadosObservacaoAcompanhamento", ondaID)
}

func (c *Cliente) VerificarReservasAcompanhamento(ctx context.Context, ondaID int64, margem time.Duration) ([]central.EventoAcompanhamento, error) {
	return um[[]central.EventoAcompanhamento](ctx, c, "VerificarReservasAcompanhamento", ondaID, margem)
}

func (c *Cliente) ConsultarAcompanhamento(ctx context.Context, coord *central.Coordenador, req central.PedidoConsultaAcompanhamento) (central.RespostaAcompanhamento, error) {
	return um[central.RespostaAcompanhamento](ctx, c, "ConsultarAcompanhamento", coord, req)
}

func (c *Cliente) ConfirmarCursorAcompanhamento(ctx context.Context, req central.PedidoConfirmacaoCursor) (central.ResultadoConfirmacaoCursor, error) {
	return um[central.ResultadoConfirmacaoCursor](ctx, c, "ConfirmarCursorAcompanhamento", req)
}

func (c *Cliente) RegistrarMetricaAcompanhamento(ctx context.Context, m central.AmostraMetricaAcompanhamento) (bool, error) {
	return um[bool](ctx, c, "RegistrarMetricaAcompanhamento", m)
}

func (c *Cliente) ConsultarMetricasAcompanhamento(ctx context.Context, f central.FiltroMetricasAcompanhamento) (central.ResumoMetricasAcompanhamento, error) {
	return um[central.ResumoMetricasAcompanhamento](ctx, c, "ConsultarMetricasAcompanhamento", f)
}
func (c *Cliente) ConsultarValidacaoVariantes(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.AlvoVariantes) (central.MatrizVariantes, error) {
	return um[central.MatrizVariantes](ctx, c, "ConsultarValidacaoVariantes", coord, ref, p)
}
func (c *Cliente) RegistrarValidacaoVariantes(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.LoteVariantes) (central.MatrizVariantes, error) {
	return um[central.MatrizVariantes](ctx, c, "RegistrarValidacaoVariantes", coord, ref, p)
}

func (c *Cliente) RegistrarEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEspera) (central.EsperaTecnica, error) {
	return um[central.EsperaTecnica](ctx, c, "RegistrarEsperaTecnica", coord, ref, p)
}

func (c *Cliente) AtualizarEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEspera) (central.EsperaTecnica, error) {
	return um[central.EsperaTecnica](ctx, c, "AtualizarEsperaTecnica", coord, ref, p)
}

func (c *Cliente) ResolverEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.PedidoEspera) (central.EsperaTecnica, error) {
	return um[central.EsperaTecnica](ctx, c, "ResolverEsperaTecnica", coord, ref, p)
}

func (c *Cliente) ConsultarEsperasTecnicas(ctx context.Context, onda int64, ref *refs.US) ([]central.EsperaTecnica, error) {
	return um[[]central.EsperaTecnica](ctx, c, "ConsultarEsperasTecnicas", onda, ref)
}

func (c *Cliente) VerificarEsperasTecnicas(ctx context.Context, onda int64) ([]central.EventoAcompanhamento, error) {
	return um[[]central.EventoAcompanhamento](ctx, c, "VerificarEsperasTecnicas", onda)
}

func (c *Cliente) AtualizarStatusComEsperaTecnica(ctx context.Context, coord *central.Coordenador, ref refs.US, m central.MudancaStatus, p central.PedidoEspera) (central.US, bool, error) {
	return dois[central.US, bool](ctx, c, "AtualizarStatusComEsperaTecnica", coord, ref, m, p)
}

func (c *Cliente) RegistrarEscaladaComReavaliacao(ctx context.Context, coord *central.Coordenador, ref refs.US, p central.EscaladaTecnica, condicao string, prazo *time.Time) ([]central.RevisaoClasseDecisao, error) {
	return um[[]central.RevisaoClasseDecisao](ctx, c, "RegistrarEscaladaComReavaliacao", coord, ref, p, condicao, prazo)
}

func (c *Cliente) ListarOndasAcompanhamento(ctx context.Context, p central.DescobertaOndas) (central.ConjuntoOndas, error) {
	return um[central.ConjuntoOndas](ctx, c, "ListarOndasAcompanhamento", p)
}
func (c *Cliente) ReconciliarEntregasOnda(ctx context.Context, p central.PedidoEntregas) (central.QuadroEntregas, error) {
	return um[central.QuadroEntregas](ctx, c, "ReconciliarEntregasOnda", p)
}

func (c *Cliente) RegistrarWorker(ctx context.Context, r central.WorkerRegistro) (central.WorkerSessao, error) {
	return um[central.WorkerSessao](ctx, c, "RegistrarWorker", r)
}

func (c *Cliente) AtualizarWorker(ctx context.Context, u central.WorkerAtualizacao) (central.WorkerSessao, error) {
	return um[central.WorkerSessao](ctx, c, "AtualizarWorker", u)
}

func (c *Cliente) ConsultarWorkerAtivo(ctx context.Context, f central.FiltroWorkerAtivo) (*central.WorkerSessao, error) {
	return um[*central.WorkerSessao](ctx, c, "ConsultarWorkerAtivo", f)
}

func (c *Cliente) ListarWorkersAtivos(ctx context.Context, f central.FiltroWorkers) ([]central.WorkerSessao, error) {
	return um[[]central.WorkerSessao](ctx, c, "ListarWorkersAtivos", f)
}

func (c *Cliente) PausarOnda(ctx context.Context, coord string, id int64, motivo string) (central.Onda, error) {
	return um[central.Onda](ctx, c, "PausarOnda", coord, id, motivo)
}

func (c *Cliente) RetomarOnda(ctx context.Context, coord string, id int64) (central.Onda, error) {
	return um[central.Onda](ctx, c, "RetomarOnda", coord, id)
}

func (c *Cliente) AvaliarInatividade(ctx context.Context, ondaID int64) error {
	return c.nenhum(ctx, "AvaliarInatividade", ondaID)
}

func (c *Cliente) AvisosInatividadePendentes(ctx context.Context) ([]central.AvisoInatividade, error) {
	return um[[]central.AvisoInatividade](ctx, c, "AvisosInatividadePendentes")
}

func (c *Cliente) ConfirmarAvisoInatividade(ctx context.Context, ondaID int64, chave string) error {
	return c.nenhum(ctx, "ConfirmarAvisoInatividade", ondaID, chave)
}

func (c *Cliente) RegistrarFalhaAvisoInatividade(ctx context.Context, ondaID int64, chave, motivo string) error {
	return c.nenhum(ctx, "RegistrarFalhaAvisoInatividade", ondaID, chave, motivo)
}

func (c *Cliente) RegistrarEnvioWorker(ctx context.Context, e central.EnvioWorkerEvento) error {
	return c.nenhum(ctx, "RegistrarEnvioWorker", e)
}

func (c *Cliente) ReportarTelemetriaDaemon(ctx context.Context, r central.ReporteTelemetriaDaemon) error {
	return c.nenhum(ctx, "ReportarTelemetriaDaemon", r)
}

func (c *Cliente) ConsultarEstatisticasConsolidadas(ctx context.Context, f central.FiltroEstatisticas) (central.RelatorioEstatisticas, error) {
	return um[central.RelatorioEstatisticas](ctx, c, "ConsultarEstatisticasConsolidadas", f)
}
