package web

import (
	"context"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// Fonte é tudo o que a web lê (spec §2.1). A tela sai do snapshot, nunca de consulta do handler:
// o projeto multi-máquina troca esta interface, não a tela. A escrita (ResponderPendencia) fica
// no *central.Store e é a única.
type Fonte interface {
	ListarHistoricoOndas(context.Context, central.FiltroHistorico) (central.HistoricoOndas, error)
	HistoricoDaOnda(context.Context, int64) (central.HistoricoUS, error)
	Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error)
	SnapshotWeb(ctx context.Context, incluirEncerradas bool) (central.SnapshotWeb, error)
	SnapshotCentralWeb(ctx context.Context) (central.SnapshotWeb, error)
	SnapshotProjetoWeb(ctx context.Context, slug string) (central.SnapshotProjetoWeb, error)
	OndaWeb(ctx context.Context, id int64) (*central.Onda, *central.PaneCoordApresentacao, error)
	PendenciasWeb(ctx context.Context) (central.PendenciasWeb, error)
	PaginaPendenciasWeb(ctx context.Context, f central.FiltroPendenciasWeb) (central.PaginaPendenciasWeb, error)
	VerOnda(ctx context.Context, id int64) (central.Onda, error)
	VerPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend) (central.Pendencia, error)
	HistoricoRespostas(ctx context.Context, p refs.Pend) ([]central.RespostaRegistrada, error)
	LerUS(ctx context.Context, u refs.US) (central.US, error)
	ListarPendencias(ctx context.Context, f central.FiltroPendencias) ([]central.Pendencia, error)
	ContarPendencias(ctx context.Context, f central.FiltroPendencias) (int, error)
	Diario(ctx context.Context, coord *central.Coordenador, f central.FiltroDiario) ([]central.Evento, error)
	ContarDiario(ctx context.Context, coord *central.Coordenador, f central.FiltroDiario) (int, error)
	// LerSpecCache é a spec da US com a versão guardada do SHA (vazio é a da ref atual).
	LerSpecCache(ctx context.Context, u refs.US, sha string) (central.SpecCache, error)
	// ResumoCabecalhoWeb lê contagens de abas e máquinas para o cabeçalho sem carregar o snapshot inteiro.
	ResumoCabecalhoWeb(ctx context.Context) (central.ResumoCabecalhoWeb, error)
	// PaginaHistoricoWeb lê contagem e página de pendências resolvidas numa única transação.
	PaginaHistoricoWeb(ctx context.Context, pagina, limite int) (central.PaginaHistoricoWeb, error)
	// DetalhePendenciaWeb lê todos os dados específicos da página GET /p/{projeto}/{ref}/{n} numa única transação.
	DetalhePendenciaWeb(ctx context.Context, p refs.Pend) (central.DetalhePendenciaWeb, error)
	// ConsultarEstatisticasConsolidadas devolve o resumo consolidado dos 4 blocos respeitando papéis.
	ConsultarEstatisticasConsolidadas(ctx context.Context, f central.FiltroEstatisticas) (central.RelatorioEstatisticas, error)
}

var _ Fonte = (*central.Store)(nil)

// fonte é de onde as páginas leem: Leitura, se o servidor tem uma (testes), senão o Store.
func (s *Servidor) fonte() Fonte {
	if s.Leitura != nil {
		return s.Leitura
	}
	return s.St
}
