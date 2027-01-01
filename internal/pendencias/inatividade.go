package pendencias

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
)

// ArquivoInatividadeEntregues guarda, no diretório de estado, os avisos de destravamento por
// inatividade já entregues ao coordenador cuja confirmação na Central ainda não concluiu.
const ArquivoInatividadeEntregues = "inatividade-entregues.json"

type reciboInatividade struct {
	OndaID int64  `json:"onda_id"`
	Chave  string `json:"chave"`
}

// TextoAvisoInatividade formata o prompt de uma linha enviado ao coordenador no 1º patamar (D5/D6).
func TextoAvisoInatividade(av central.AvisoInatividade) string {
	pat := strings.TrimSpace(av.PatamarRotulo)
	if pat == "" {
		pat = "1h"
	}
	return fmt.Sprintf("[orq] onda #%d sem atualizações há %s — confira com orq onda ver %d e orq onda proxima %d (ou pause com orq onda pausar %d)",
		av.OndaID, pat, av.OndaID, av.OndaID, av.OndaID)
}

// ServicoInatividade roda no daemon da máquina da onda: aciona a avaliação de inatividade e
// entrega o prompt único de destravamento ao coordenador no 1º patamar atingido (US #194).
type ServicoInatividade struct {
	St          api.Central
	Av          Avisador
	DirEstado   string
	BackoffBase time.Duration
	BackoffMax  time.Duration
	Now         func() time.Time
	Log         func(format string, args ...any)

	backoff  *BackoffDestino
	semMarca map[string]reciboInatividade
	lido     bool
}

func (s *ServicoInatividade) obterBackoff() *BackoffDestino {
	if s.BackoffBase <= 0 {
		return nil
	}
	if s.backoff == nil {
		maxDur := s.BackoffMax
		if maxDur <= 0 {
			maxDur = 30 * time.Second
		}
		s.backoff = &BackoffDestino{Base: s.BackoffBase, Max: maxDur, Now: s.Now}
	}
	return s.backoff
}

func (s *ServicoInatividade) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(f, a...)
	}
}

func (s *ServicoInatividade) carregar() {
	if s.lido {
		return
	}
	s.lido = true
	if s.semMarca == nil {
		s.semMarca = map[string]reciboInatividade{}
	}
	if s.DirEstado == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(s.DirEstado, ArquivoInatividadeEntregues))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.logf("%s ilegível: %v", ArquivoInatividadeEntregues, err)
		return
	}
	var lista []reciboInatividade
	if err := json.Unmarshal(b, &lista); err != nil {
		s.logf("%s ilegível: %v", ArquivoInatividadeEntregues, err)
		return
	}
	for _, r := range lista {
		if r.Chave != "" && r.OndaID > 0 {
			s.semMarca[r.Chave] = r
		}
	}
}

func (s *ServicoInatividade) guardar() {
	if s.DirEstado == "" {
		return
	}
	chaves := make([]string, 0, len(s.semMarca))
	for k := range s.semMarca {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	lista := make([]reciboInatividade, 0, len(chaves))
	for _, k := range chaves {
		lista = append(lista, s.semMarca[k])
	}
	b, err := json.Marshal(lista)
	if err == nil {
		destino := filepath.Join(s.DirEstado, ArquivoInatividadeEntregues)
		if err = os.WriteFile(destino+".tmp", b, 0o600); err == nil {
			err = os.Rename(destino+".tmp", destino)
		}
	}
	if err != nil {
		s.logf("não gravei %s: %v", ArquivoInatividadeEntregues, err)
	}
}

// Ciclo reconcilia recibos pendentes, avalia inatividade das ondas próprias e entrega eventuais
// prompts de destravamento pendentes.
func (s *ServicoInatividade) Ciclo(ctx context.Context) error {
	if s == nil || s.St == nil || s.Av == nil {
		return nil
	}
	s.carregar()
	var primeiroErro error

	// 1. Conclui confirmações pendentes de avisos já entregues antes de um reinício.
	if len(s.semMarca) > 0 {
		chaves := make([]string, 0, len(s.semMarca))
		for k := range s.semMarca {
			chaves = append(chaves, k)
		}
		sort.Strings(chaves)
		mudou := false
		for _, k := range chaves {
			if ctx.Err() != nil {
				break
			}
			rec := s.semMarca[k]
			if err := s.St.ConfirmarAvisoInatividade(ctx, rec.OndaID, rec.Chave); err != nil {
				if primeiroErro == nil {
					primeiroErro = err
				}
				continue
			}
			delete(s.semMarca, k)
			mudou = true
		}
		if mudou {
			s.guardar()
		}
	}

	// 2. Avalia inatividade para ondas próprias com os dados mais recentes da máquina.
	if err := s.St.AvaliarInatividade(ctx, 0); err != nil {
		if primeiroErro == nil {
			primeiroErro = err
		}
	}

	// 3. Consome avisos pendentes e entrega o prompt único ao coordenador.
	pendentes, err := s.St.AvisosInatividadePendentes(ctx)
	if err != nil {
		if primeiroErro == nil {
			primeiroErro = err
		}
		return primeiroErro
	}
	bo := s.obterBackoff()
	for _, av := range pendentes {
		if ctx.Err() != nil {
			break
		}
		if _, jaEntregue := s.semMarca[av.Chave]; jaEntregue {
			continue
		}
		if bo != nil && !bo.PodeTentar(av.Coordenador) {
			continue
		}
		// Verifica ausência permanente de destino antes de chamar o Avisador.
		if av.Runtime == central.RuntimeHerdrCore {
			if av.VinculoInstancia == nil || strings.TrimSpace(av.VinculoInstancia.InstanciaReceptorID) == "" {
				_ = s.St.RegistrarFalhaAvisoInatividade(ctx, av.OndaID, av.Chave, "sem receptor dedicado no herdr-core")
				continue
			}
		} else if strings.TrimSpace(av.Pane) == "" {
			_ = s.St.RegistrarFalhaAvisoInatividade(ctx, av.OndaID, av.Chave, "coordenador sem pane registrado")
			continue
		}

		texto := TextoAvisoInatividade(av)
		errAv := s.Av.Avisar(ctx, Destino{
			Coordenador:   av.Coordenador,
			Pane:          av.Pane,
			Vinculo:       av.VinculoInstancia,
			ChaveOperacao: av.Chave,
		}, texto)

		switch {
		case errAv == nil:
			if bo != nil {
				bo.Limpar(av.Coordenador)
			}
			// Grava recibo atômico local ANTES de confirmar na Central.
			s.semMarca[av.Chave] = reciboInatividade{OndaID: av.OndaID, Chave: av.Chave}
			s.guardar()
			if errConf := s.St.ConfirmarAvisoInatividade(ctx, av.OndaID, av.Chave); errConf != nil {
				if primeiroErro == nil {
					primeiroErro = errConf
				}
			} else {
				delete(s.semMarca, av.Chave)
				s.guardar()
			}
			s.logf("aviso de inatividade da onda #%d enviado a %s (%s)", av.OndaID, av.Coordenador, av.PatamarRotulo)
		case errors.Is(errAv, ErrSemCoordenador):
			if errF := s.St.RegistrarFalhaAvisoInatividade(ctx, av.OndaID, av.Chave, errAv.Error()); errF != nil && primeiroErro == nil {
				primeiroErro = errF
			}
		case errors.Is(errAv, ErrSemAvisador):
			// Sem avisador configurado: mantém pendente sem registrar falha.
		case errors.Is(errAv, ErrOcupado):
			if bo != nil {
				bo.RegistrarFalha(av.Coordenador)
			}
		default:
			if av.Runtime == central.RuntimeHerdrCore && erroReceptorPermanente(errAv) {
				if errF := s.St.RegistrarFalhaAvisoInatividade(ctx, av.OndaID, av.Chave, errAv.Error()); errF != nil && primeiroErro == nil {
					primeiroErro = errF
				}
				continue
			}
			if bo != nil {
				bo.RegistrarFalha(av.Coordenador)
			}
			s.logf("falha transitória ao avisar %s sobre onda #%d parada: %v", av.Coordenador, av.OndaID, errAv)
		}
	}
	return primeiroErro
}

func erroReceptorPermanente(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sem receptor") ||
		strings.Contains(msg, "receptor ausente") ||
		strings.Contains(msg, "vínculo ausente") ||
		strings.Contains(msg, "vinculo ausente") ||
		strings.Contains(msg, "instancia_incompativel")
}
