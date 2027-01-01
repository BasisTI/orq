package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/BasisTI/orq/internal/api"
	"io"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/output"
)

// Tudo o que vai para o terminal passa por output.Quote: textos de pendência e títulos vêm de
// outros agentes e não podem quebrar ou disfarçar a linha.
var q = output.Quote

func writeJSON(w io.Writer, v any) error { return output.WriteJSON(w, v) }

// textoCoord escreve o coordenador. ref diz o pane pelo nome (workspace/pane), vazio sem pane.
func textoCoord(w io.Writer, c central.Coordenador, ref string) error {
	pane := ou(c.PaneID)
	if ref != "" {
		pane = ref
	}
	modelo := ""
	if c.Modelo != nil {
		modelo = "  modelo " + q(*c.Modelo)
		if c.Esforco != nil {
			modelo += " " + q(*c.Esforco)
		}
	}
	_, err := fmt.Fprintf(w, "%s  pane %s  workspace %s  projeto %s%s\n", q(c.Nome), q(pane), ou(c.WorkspaceID), ou(c.ProjetoPadrao), modelo)
	return err
}

func textoOndaResumo(w io.Writer, o central.Onda) error {
	feitas := 0
	for _, u := range o.US {
		if u.Status == "done" {
			feitas++
		}
	}
	estado := ""
	if o.EncerradaEm != nil {
		estado = "  encerrada " + hora.DataHoraRFC(*o.EncerradaEm)
	} else if o.PausadaEm != nil {
		estado = "  pausada"
		if o.PausaMotivo != nil && *o.PausaMotivo != "" {
			estado += " (" + q(*o.PausaMotivo) + ")"
		}
	} else if o.Inatividade != nil && o.Inatividade.Estado == central.InatividadeParada {
		parada := "parada"
		if o.Inatividade.ParadaDesde != nil {
			parada += " " + central.Idade(*o.Inatividade.ParadaDesde, time.Now().UTC())
		}
		var extras []string
		if o.Inatividade.PatamarAtual != nil && *o.Inatividade.PatamarAtual != "" {
			extras = append(extras, "patamar "+*o.Inatividade.PatamarAtual)
		}
		switch o.Inatividade.AvisoCoordEstado {
		case central.AvisoCoordEnviado:
			if o.Inatividade.AvisoCoordEm != nil {
				extras = append(extras, "coordenador avisado "+hora.DataHoraRFC(*o.Inatividade.AvisoCoordEm))
			} else {
				extras = append(extras, "coordenador avisado")
			}
		case central.AvisoCoordPendente:
			extras = append(extras, "aviso ao coordenador pendente")
		case central.AvisoCoordFalhou:
			extras = append(extras, "aviso ao coordenador falhou")
		}
		if len(extras) > 0 {
			parada += " (" + strings.Join(extras, "; ") + ")"
		}
		estado = "  " + parada
	}
	nome := ""
	if o.Nome != "" {
		nome = "  nome " + q(o.Nome)
	} else if o.EncerradaEm == nil {
		nome = "  (sem nome: o orq não renomeia o pane do coordenador por esta onda)"
	}
	if o.Modelo != nil {
		estado += "  modelo " + q(*o.Modelo)
		if o.Esforco != nil {
			estado += " " + q(*o.Esforco)
		}
	}
	if o.Maquina != nil {
		estado += "  máquina " + q(o.Maquina.Nome) + " (" + estadoMaquina(*o.Maquina) + ")"
	}
	_, err := fmt.Fprintf(w, "onda %d  %s%s  [%s · até %s · %s]  %d/%d done%s\n", o.ID, q(o.Titulo), nome, q(o.Coordenador), o.AutorizacaoAte, o.Ordem, feitas, len(o.US), estado)
	return err
}

func textoOnda(w io.Writer, o central.Onda) error {
	if err := textoOndaResumo(w, o); err != nil {
		return err
	}
	for _, u := range o.US {
		dep := ""
		if len(u.DependeDe) > 0 {
			dep = "  depende de " + strings.Join(u.DependeDe, ", ")
		}
		if _, err := fmt.Fprintf(w, "  %d. %-20s %s%s\n", u.Posicao, u.Chave, linhaStatus(u), dep); err != nil {
			return err
		}
		for _, m := range u.MRs {
			estado := ""
			if m.Estado != nil {
				estado = " [" + q(*m.Estado) + "]"
			}
			if _, err := fmt.Fprintf(w, "       MR %s%s%s\n", m.URL, estado, iacTexto(m.IaC)); err != nil {
				return err
			}
			if m.DraftComPrecondicao() {
				if _, err := fmt.Fprintf(w, "          pré-condição: %s\n", q(*m.Precondicao)); err != nil {
					return err
				}
			}
		}
		for _, p := range u.Pendencias {
			if err := textoPendencia(w, p, "       "); err != nil {
				return err
			}
		}
	}
	return nil
}

func linhaStatus(u central.US) string {
	s := u.Status
	if u.Rodada != nil {
		s += fmt.Sprintf(" r%d", *u.Rodada)
	}
	if u.Papel != nil {
		s += " " + *u.Papel
	}
	if u.ModeloExecutor != nil || u.ModeloRevisor != nil {
		if u.ModeloExecutor != nil {
			s += " exec:" + q(*u.ModeloExecutor)
			if u.EsforcoExecutor != nil {
				s += " " + q(*u.EsforcoExecutor)
			}
		}
		if u.ModeloRevisor != nil {
			s += " rev:" + q(*u.ModeloRevisor)
			if u.EsforcoRevisor != nil {
				s += " " + q(*u.EsforcoRevisor)
			}
		}
	} else if u.Modelo != nil {
		s += " " + q(*u.Modelo)
		if u.Esforco != nil {
			s += " " + q(*u.Esforco)
		}
	}
	if u.PaneID != nil {
		pane := *u.PaneID
		if u.Herdr != nil && u.Herdr.Referencia != nil {
			pane = *u.Herdr.Referencia
		}
		s += " pane " + q(pane)
		if u.Herdr != nil && u.Herdr.Status != nil {
			s += " (" + q(*u.Herdr.Status) + ")"
		}
	}
	if u.Taiga.Status != nil {
		s += "  taiga " + q(*u.Taiga.Status)
	}
	return s
}

func textoProxima(w io.Writer, p central.Proxima) error {
	var err error
	if p.US != nil {
		_, err = fmt.Fprintf(w, "próxima: %s (%s)\n", p.US.Chave, p.US.ID)
	} else {
		_, err = fmt.Fprintf(w, "nada elegível: %s\n", q(p.Motivo))
	}
	if err != nil {
		return err
	}
	if len(p.Elegiveis) > 1 {
		if _, err := fmt.Fprintf(w, "elegíveis: %s\n", strings.Join(p.Elegiveis, ", ")); err != nil {
			return err
		}
	}
	for _, b := range p.Bloqueadas {
		if _, err := fmt.Fprintf(w, "bloqueada: %s %s\n", b.US, b.Motivo); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "limite (%s): %s\n", p.AutorizacaoAte, p.Limite); err != nil {
		return err
	}
	if e := p.Encerramento; e != nil {
		if _, err := fmt.Fprintf(w, "próximo passo: %s\n", e.Passo); err != nil {
			return err
		}
		for _, f := range e.Faltam {
			if _, err := fmt.Fprintf(w, "falta: %s\n", q(f)); err != nil {
				return err
			}
		}
	}
	return nil
}

func textoPendencia(w io.Writer, p central.Pendencia, recuo string) error {
	estado := p.Estado
	switch {
	case !p.Aberta:
		if p.Resposta != nil {
			estado += ": " + q(*p.Resposta)
		}
	case p.Estado == central.EstadoRespondida:
		estado += ": " + q(respostaCurta(p))
		if p.SemCoordenador {
			estado += ", sem coordenador"
		}
	}
	marcas := ""
	if !p.TemDetalhe {
		marcas += "  [sem detalhe]"
	}
	if p.ArquivoAlterado {
		marcas += "  [arquivo alterado depois do registro]"
	}
	_, err := fmt.Fprintf(w, "%s%s  %s  %s  (%s)  (%s)%s\n", recuo, p.ID, p.Tipo, q(p.Texto), estado, p.US, marcas)
	return err
}

// textoOpcaoEscolhida é "opção N (título)" da resposta, ou vazio se ela não escolheu opção.
func textoOpcaoEscolhida(p central.Pendencia) string {
	if p.RespostaOpcao == nil {
		return ""
	}
	for _, o := range p.Opcoes {
		if o.ID == *p.RespostaOpcao {
			return fmt.Sprintf("opção %d (%s)", o.ID, o.Titulo)
		}
	}
	return fmt.Sprintf("opção %d", *p.RespostaOpcao)
}

// respostaCurta resume a resposta da pessoa numa linha: a opção e o começo do texto.
func respostaCurta(p central.Pendencia) string {
	var partes []string
	if p.RespostaOpcao != nil {
		for _, o := range p.Opcoes {
			if o.ID == *p.RespostaOpcao {
				partes = append(partes, fmt.Sprintf("opção %d (%s)", o.ID, o.Titulo))
			}
		}
		if len(partes) == 0 {
			partes = append(partes, fmt.Sprintf("opção %d", *p.RespostaOpcao))
		}
	}
	if p.Resposta != nil {
		t := strings.Join(strings.Fields(*p.Resposta), " ")
		if r := []rune(t); len(r) > 60 {
			t = string(r[:59]) + "…"
		}
		partes = append(partes, `"`+t+`"`)
	}
	return strings.Join(partes, " ")
}

func textoEvento(w io.Writer, e central.Evento) error {
	_, err := fmt.Fprintf(w, "%s  %s  %s  %s  %s\n", hora.DataHoraRFC(e.TS), ou(e.Coordenador), e.Tipo, ou(e.US), q(detalheLegivel(e.Detalhe)))
	return err
}

func iacTexto(iac bool) string {
	if iac {
		return " [IaC]"
	}
	return ""
}

func ou(s *string) string {
	if s == nil {
		return "-"
	}
	return q(*s)
}

// detalheLegivel converte apenas instantes do sistema na cópia para texto.
func detalheLegivel(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return string(raw)
	}
	alterado := hora.Anterior(m)
	for _, campo := range []string{"origem_em", "observado_em"} {
		if v, ok := m[campo].(string); ok {
			m[campo] = hora.DataHoraRFC(v)
			alterado = true
		}
	}
	if !alterado {
		return string(raw)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(m) != nil {
		return string(raw)
	}
	return strings.TrimSpace(b.String())
}

// refPane é o pane do coordenador como a pessoa o acha; vazio quando ele não tem pane.
func refPane(ctx context.Context, st api.Central, c central.Coordenador) string {
	if c.PaneID == nil {
		return ""
	}
	return st.ReferenciaPane(ctx, *c.PaneID)
}
