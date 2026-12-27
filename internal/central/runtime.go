package central

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/BasisTI/orq/internal/output"
)

// Runtimes suportados pela Central.
const (
	RuntimeHerdr     = "herdr"
	RuntimeHerdrCore = "herdr-core"
)

// VersaoAPIDesktop é a menor versão de API que conhece o domínio de sessão e o
// vínculo imutável de instância do Herdr Desktop (US #159).
const VersaoAPIDesktop = 20

// VersaoAPIConfirmacaoAtomica é a menor versão de API em que ConfirmarEnvioDespacho
// projeta o status da US e grava a telemetria atomicamente na mesma transação SQL (US #180).
// Clientes anteriores dentro da janela de compatibilidade preservam a semântica anterior;
// clientes novos conferem explicitamente via CapacidadesDespacho antes de qualquer envio
// para evitar colisão silenciosa com versões homônimas de outra branch (ex.: main v21..v25).
const VersaoAPIConfirmacaoAtomica = 21

// CapacidadesDespacho anuncia explicitamente as garantias transacionais de despacho
// suportadas pelo servidor da Central (US #180 R9).
type CapacidadesDespacho struct {
	ConfirmacaoAtomicaUS bool `json:"confirmacao_atomica_us"`
}

// CapacidadesDespacho devolve as garantias transacionais de despacho suportadas por esta Store.
func (s *Store) CapacidadesDespacho(_ context.Context) (CapacidadesDespacho, error) {
	return CapacidadesDespacho{ConfirmacaoAtomicaUS: true}, nil
}

// VinculoInstancia é uma versão imutável do vínculo do coordenador no momento do registro.
// Toda onda criada fixa VinculoInstanciaID, e todas as reservas posteriores (despacho,
// avisos de pendência e avisos de CI) derivam dessa versão — mesmo que um novo ocupante
// renove o cadastro em coordenador_maquina antes da primeira reserva.
type VinculoInstancia struct {
	ID                   int64   `json:"id"`
	Coordenador          string  `json:"coordenador"`
	DonoID               string  `json:"dono_id,omitempty"`
	MaquinaID            int64   `json:"maquina_id"`
	Runtime              string  `json:"runtime"`
	CanalRuntime         string  `json:"canal_runtime"`
	CoreID               string  `json:"core_id"`
	PaneID               string  `json:"pane_id"`
	WorkspaceID          *string `json:"workspace_id,omitempty"`
	InstanciaReceptorID  string  `json:"instancia_receptor_id,omitempty"`
	InstanciaFingerprint string  `json:"instancia_fingerprint,omitempty"`
	CriadoEm             string  `json:"criado_em"`
}

// NormalizarRuntime valida e normaliza o nome do runtime. Vazio retorna "" (caller decide
// se herda o persistido ou assume RuntimeHerdr em criação nova).
func NormalizarRuntime(rt string) (string, error) {
	rt = strings.TrimSpace(rt)
	if rt == "" {
		return "", nil
	}
	switch rt {
	case RuntimeHerdr, RuntimeHerdrCore:
		return rt, nil
	default:
		return "", uso(fmt.Sprintf("runtime %q inválido", rt), "use herdr ou herdr-core")
	}
}

// NormalizarCanalRuntime remove espaços e valida contra caracteres de controle.
// Nunca devolve NULL: a sessão padrão é representada deterministicamente por "".
func NormalizarCanalRuntime(canal string) (string, error) {
	canal = strings.TrimSpace(canal)
	if temControle(canal) {
		return "", uso("canal de runtime com caractere de controle", "")
	}
	return canal, nil
}

// ChaveCacheSessao monta a chave particionada do cache da fonte herdr por
// (maquina_id, runtime, canal_runtime, core_id). Para o caso legado padrão
// (runtime herdr, canal vazio, core vazio), preserva a chave histórica chaveHerdr(m).
func ChaveCacheSessao(maquina int64, runtime, canal, coreID string) string {
	rt := strings.TrimSpace(runtime)
	canal = strings.TrimSpace(canal)
	coreID = strings.TrimSpace(coreID)
	if (rt == "" || rt == RuntimeHerdr) && canal == "" && coreID == "" {
		return chaveHerdr(maquina)
	}
	if rt == "" {
		rt = RuntimeHerdr
	}
	return fmt.Sprintf("sessao:%d:%s:%s:%s", maquina, rt, canal, coreID)
}

// exigirAPIDesktop recusa mutações ou leituras incompatíveis de clientes < v19 sobre
// recursos herdr-core (A4).
func exigirAPIDesktop(ctx context.Context, operacao string) error {
	if v, ok := VersaoAPIDoContexto(ctx); ok && v > 0 && v < VersaoAPIDesktop {
		return &output.Error{
			Code: "operacao_incompativel_versao",
			Cause: fmt.Sprintf("a operação %s sobre recurso herdr-core exige a API v%d ou superior e este cliente fala a API v%d",
				operacao, VersaoAPIDesktop, v),
			Recovery: "atualize este orq com orq upgrade",
			Exit:     output.ExitConflict,
		}
	}
	return nil
}

// carregarVinculoInstancia lê uma versão imutável de vínculo por id.
func carregarVinculoInstancia(ctx context.Context, q querier, id int64) (*VinculoInstancia, error) {
	if id <= 0 {
		return nil, nil
	}
	var v VinculoInstancia
	err := q.QueryRowContext(ctx, `SELECT id, coordenador, dono_id, maquina_id, runtime, canal_runtime, core_id, pane_id, workspace_id, instancia_receptor_id, instancia_fingerprint, criado_em
		FROM coordenador_vinculo_instancia WHERE id = ?`, id).
		Scan(&v.ID, &v.Coordenador, &v.DonoID, &v.MaquinaID, &v.Runtime, &v.CanalRuntime, &v.CoreID, &v.PaneID, &v.WorkspaceID, &v.InstanciaReceptorID, &v.InstanciaFingerprint, &v.CriadoEm)
	if semLinha(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// ConsultarVinculoInstancia devolve a versão imutável de vínculo pelo id, validando
// estritamente o titular (dono_id) e a máquina originais gravados no vínculo histórico (B1).
// Um segundo usuário que reutilize o nome do coordenador nunca lê vínculos históricos do anterior.
func (s *Store) ConsultarVinculoInstancia(ctx context.Context, id int64) (*VinculoInstancia, error) {
	if id <= 0 {
		return nil, uso("vinculo_instancia_id obrigatório", "")
	}
	var out *VinculoInstancia
	err := s.ler(ctx, func(tx *tx) error {
		v, err := carregarVinculoInstancia(ctx, tx, id)
		if err != nil {
			return err
		}
		if v == nil {
			return naoEncontrado(fmt.Sprintf("vínculo de instância %d não encontrado", id), "")
		}
		if u, ok := UsuarioDoContexto(ctx); ok && !u.Gerente {
			if v.DonoID == "" || v.DonoID != u.ID {
				return naoEncontrado(fmt.Sprintf("vínculo de instância %d não encontrado", id), "")
			}
		}
		if agindo(ctx) {
			if m, errM := maquinaLida(ctx, tx); errM == nil && m > 0 && v.MaquinaID > 0 && v.MaquinaID != m {
				return naoEncontrado(fmt.Sprintf("vínculo de instância %d não encontrado", id), "")
			}
		}
		out = v
		return nil
	})
	return out, err
}

// criarVinculoInstancia grava uma nova linha imutável em coordenador_vinculo_instancia.
func (s *Store) criarVinculoInstancia(ctx context.Context, tx *tx, v VinculoInstancia) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO coordenador_vinculo_instancia
		(coordenador, dono_id, maquina_id, runtime, canal_runtime, core_id, pane_id, workspace_id, instancia_receptor_id, instancia_fingerprint, criado_em)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		v.Coordenador, v.DonoID, v.MaquinaID, v.Runtime, v.CanalRuntime, v.CoreID, v.PaneID, v.WorkspaceID, v.InstanciaReceptorID, v.InstanciaFingerprint, s.agora()).Scan(&id)
	return id, err
}

// paneEVinculoDeAviso devolve o pane e o vínculo imutável fixado na criação da onda (A1 / R2 #1).
// Primeiro valida pelo paneDeAviso que o coordenador ainda pertence ao dono da onda (preservando
// a regra de papéis/usuários em destino_test.go); quando válido e a onda é herdr-core (ou tem
// vínculo imutável), devolve estritamente a versão imutável fixada na criação da onda.
func paneEVinculoDeAviso(ctx context.Context, q querier, ondaID int64) (*string, *VinculoInstancia, error) {
	paneAtual, err := paneDeAviso(ctx, q, ondaID)
	if err != nil || paneAtual == nil {
		return nil, nil, err
	}
	var vinculoID sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT vinculo_instancia_id FROM onda WHERE id = ?`, ondaID).Scan(&vinculoID); err != nil && !semLinha(err) {
		return nil, nil, err
	}
	if vinculoID.Valid && vinculoID.Int64 > 0 {
		v, err := carregarVinculoInstancia(ctx, q, vinculoID.Int64)
		if err != nil {
			return nil, nil, err
		}
		if v != nil {
			if v.Runtime == RuntimeHerdrCore && v.PaneID != "" {
				p := v.PaneID
				return &p, v, nil
			}
			return paneAtual, v, nil
		}
	}
	return paneAtual, nil, nil
}
