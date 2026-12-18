package consumo

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// EntradaLinhaDeBase representa uma entrada versionada (histórica pendente de revalidação ou cenário sintético repetível).
type EntradaLinhaDeBase struct {
	ID          string                     `json:"id"`
	Descricao   string                     `json:"descricao"`
	OrigemDados string                     `json:"origem_dados"` // "historico_taiga_pendente_revalidacao" ou "cenario_sintetico_repetivel"
	Recorte     central.RecorteBaseConsumo `json:"recorte"`
	Resumo      central.ResumoConsumo      `json:"resumo"`
}

// ArquivoLinhaDeBase é o contrato JSON versionado publicado em docs/eficiencia/linha-de-base-v1.json.
type ArquivoLinhaDeBase struct {
	Versao   int                  `json:"versao"`
	GeradoEm string               `json:"gerado_em"`
	Metodo   string               `json:"metodo"`
	Entradas []EntradaLinhaDeBase `json:"entradas"`
}

// CarregarLinhaDeBase lê e valida o arquivo JSON versionado da linha de base.
func CarregarLinhaDeBase(caminho string) (ArquivoLinhaDeBase, error) {
	dados, err := os.ReadFile(caminho)
	if err != nil {
		return ArquivoLinhaDeBase{}, &output.Error{
			Code:     "uso",
			Cause:    "não foi possível ler o arquivo de linha de base",
			Recovery: "verifique o caminho informado em --comparar-base",
			Exit:     output.ExitUsage,
		}
	}
	var arq ArquivoLinhaDeBase
	dec := json.NewDecoder(strings.NewReader(string(dados)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&arq); err != nil {
		return ArquivoLinhaDeBase{}, &output.Error{
			Code:     "uso",
			Cause:    "arquivo de linha de base inválido",
			Recovery: "use um JSON válido gerado no schema versionado de docs/eficiencia/linha-de-base-v1.json",
			Exit:     output.ExitUsage,
		}
	}
	if arq.Versao < 1 || len(arq.Entradas) == 0 {
		return ArquivoLinhaDeBase{}, &output.Error{
			Code:     "uso",
			Cause:    "arquivo de linha de base sem versão válida ou sem entradas",
			Recovery: "verifique o arquivo versionado da linha de base",
			Exit:     output.ExitUsage,
		}
	}
	return arq, nil
}

// BuscarEntrada localiza uma entrada específica pelo ID dentro do arquivo de linha de base.
func (a ArquivoLinhaDeBase) BuscarEntrada(id string) (EntradaLinhaDeBase, error) {
	id = strings.TrimSpace(id)
	if id == "" && len(a.Entradas) == 1 {
		return a.Entradas[0], nil
	}
	for _, e := range a.Entradas {
		if e.ID == id {
			return e, nil
		}
	}
	var ids []string
	for _, e := range a.Entradas {
		ids = append(ids, e.ID)
	}
	return EntradaLinhaDeBase{}, &output.Error{
		Code:     "uso",
		Cause:    fmt.Sprintf("entrada %q não encontrada na linha de base", id),
		Recovery: "informe --base-id com um dos valores: " + strings.Join(ids, ", "),
		Exit:     output.ExitUsage,
	}
}
