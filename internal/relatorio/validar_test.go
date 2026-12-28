package relatorio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidarParidadeScript(t *testing.T) {
	dir := t.TempDir()

	gravar := func(nome, conteudo string) string {
		t.Helper()
		p := filepath.Join(dir, nome)
		if err := os.WriteFile(p, []byte(conteudo), 0o600); err != nil {
			t.Fatalf("gravar %s: %v", nome, err)
		}
		return p
	}

	check := func(nome string, espRC int, espMotivo string, opts Opcoes) Resultado {
		t.Helper()
		res, rc := Validar(opts)
		if rc != espRC || res.Motivo != espMotivo {
			t.Fatalf("%s: rc=%d (esp %d) motivo=%q (esp %q) res=%+v", nome, rc, espRC, res.Motivo, espMotivo, res)
		}
		return res
	}

	// 1. Ausente
	check("relatório ausente", 1, "ausente", Opcoes{
		Arquivo: filepath.Join(dir, "nao-existe.md"), Rodada: 6, SHA: "0bc4805",
	})

	// 2. Vazio
	vazio := gravar("vazio.md", "")
	check("relatório vazio", 1, "vazio", Opcoes{Arquivo: vazio, Rodada: 6, SHA: "0bc4805"})

	// 3. Antigo
	antigo := gravar("antigo.md", "# Relatório R6\nRodada: 6\nSHA: 0bc48059b5d9948237395c59d04a0d2dab65871c\nEvidências: testes passaram\n")
	tAnt := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(antigo, tAnt, tAnt); err != nil {
		t.Fatal(err)
	}
	check("relatório antigo", 1, "antigo", Opcoes{Arquivo: antigo, Rodada: 6, SHA: "0bc4805", InicioEpoch: 1797200000})

	// 4. Incompleto
	incomp := gravar("incompleto.md", "# Relatório R6\nRodada: 6\nSHA: 0bc4805\nStatus: em andamento\n")
	check("relatório incompleto", 1, "incompleto", Opcoes{Arquivo: incomp, Rodada: 6, SHA: "0bc4805"})

	// 5. Rodada divergente
	rodErr := gravar("rodada_errada.md", "# Relatório R5\nRodada: 5\nSHA: 0bc48059b5d9948237395c59d04a0d2dab65871c\nEvidências: testes passaram\n")
	check("rodada divergente", 1, "rodada_divergente", Opcoes{Arquivo: rodErr, Rodada: 6, SHA: "0bc4805"})

	// 6. SHA divergente
	shaErr := gravar("sha_errado.md", "# Relatório R6\nRodada: 6\nSHA: deadbeef1234567890\nEvidências: testes passaram\n")
	check("SHA divergente", 1, "sha_divergente", Opcoes{Arquivo: shaErr, Rodada: 6, SHA: "0bc4805"})

	// 7. Válido (prefixo casa com SHA completo)
	valido := gravar("valido.md", "# Relatório R6\nRodada: 6\nSHA: 0bc48059b5d9948237395c59d04a0d2dab65871c\nEvidências: go test -race ./... verde\n")
	check("relatório válido com prefixo SHA", 0, "ok", Opcoes{Arquivo: valido, Rodada: 6, SHA: "0bc4805"})

	// 8. S1 regressão: Base da rodada R9 não valida R9/f85b180
	falsoBase := gravar("falso_base.md", "# Entrega R2\nSHA: aaaaaaa\nBase da rodada R9: f85b180\nEvidências: ok\n")
	check("S1: base/histórico não libera R9/f85b180", 1, "rodada_divergente", Opcoes{Arquivo: falsoBase, Rodada: 9, SHA: "f85b180"})

	// 9. S1 regressão: tabela + narrativa 'em andamento'
	realR1 := gravar("real_r1.md", `# Relatório de Implementação — R1 — US orq #145
- **Rodada:** 1 (R1)

## PRs Draft e SHAs
| Repositório | PR Draft | Branch | SHA Head |
| --- | --- | --- | --- |
| `+"`BasisTI/orq`"+` | orq#78 | feat/TG-145 | `+"`f85b1800678e67f7b5e1429b150caf96786d0059`"+` |

## Evidências
- Validador rejeita marcadores como `+"`em andamento`"+` no campo de status.
- Todos os testes passaram.
`)
	check("S1: relatório real R1 com tabela e narrativa 'em andamento' é aceito", 0, "ok", Opcoes{
		Arquivo: realR1, Rodada: 1, SHA: "f85b1800678e67f7b5e1429b150caf96786d0059",
	})

	// 10. Testes: aguardando testes
	aguard := gravar("aguardando.md", "# Entrega R2\nSHA: dd3bb69\nTestes: aguardando testes\n")
	check("S1 R3: Testes aguardando testes é rejeitado", 1, "incompleto", Opcoes{Arquivo: aguard, Rodada: 2, SHA: "dd3bb69"})

	// 11. Seção ## Testes vazia
	secVazia := gravar("secao_vazia.md", "# Entrega R2\nSHA: dd3bb69\n## Testes\n")
	check("S1 R3: seção ## Testes vazia é rejeitada", 1, "incompleto", Opcoes{Arquivo: secVazia, Rodada: 2, SHA: "dd3bb69"})

	// 12. Coluna Base da tabela não casa como SHA Head
	tabBase := gravar("tabela_base.md", "# Entrega R2\n| PR | SHA Head | Base |\n| --- | --- | --- |\n| orq#78 | aaaaaaa | dd3bb69 |\n## Testes\n- go test -race ./... passou\n")
	check("S1 R3: coluna Base da tabela não libera SHA Head", 1, "sha_divergente", Opcoes{Arquivo: tabBase, Rodada: 2, SHA: "dd3bb69"})

	// 13. Seção ## Testes com subseção ### preenchida
	subOK := gravar("subsecao_ok.md", "# Entrega R3\nSHA: 8ae06ff\n## Testes e evidências\n### BasisTI/orq\n- go test -race ./... aprovado\n")
	check("S1 R3: seção ## Testes com subseção ### preenchida é aceita", 0, "ok", Opcoes{Arquivo: subOK, Rodada: 3, SHA: "8ae06ff"})

	// 14. Trocado
	trocado := gravar("trocado.md", "# Relatório R3\n- Rodada: 3\n\n| Repositório | PR | SHA Head |\n| --- | --- | --- |\n| BasisTI/orq | orq#78 | aaaaaaa |\n| BasisTI/skills | skills#101 | f85b180 |\n\n## Testes\n- go test -race ./...: PASS\n")
	check("S1 R4: SHA de skills#101 não libera orq#78", 1, "sha_divergente", Opcoes{Arquivo: trocado, Rodada: 3, SHA: "f85b180", PR: "orq#78"})
	check("S1 R4: SHA de skills#101 não libera --repo orq", 1, "sha_divergente", Opcoes{Arquivo: trocado, Rodada: 3, SHA: "f85b180", Repo: "orq"})
	check("S1 R4: SHA de skills#101 libera --pr skills#101", 0, "ok", Opcoes{Arquivo: trocado, Rodada: 3, SHA: "f85b180", PR: "skills#101"})

	// 15. Parcial
	parcial := gravar("parcial.md", "# Relatório R3\nRodada: 3\nSHA: 8ae06ff\n\n## Testes\nTestes ainda em andamento.\n")
	check("S1 R4: seção ## Testes apenas 'Testes ainda em andamento.'", 1, "incompleto", Opcoes{Arquivo: parcial, Rodada: 3, SHA: "8ae06ff"})

	// 16. Negação explícita
	negOK := gravar("negacao_ok.md", "# Relatório R3\nRodada: 3\nSHA: 8ae06ff\nTestes: todos passaram, nenhum teste pendente\n")
	check("S1 R4: negação explícita é aceita", 0, "ok", Opcoes{Arquivo: negOK, Rodada: 3, SHA: "8ae06ff"})

	// 17. Prefixo de número
	prefixo := gravar("prefixo.md", "# Entrega R1\n| PR | SHA Head |\n| --- | --- |\n| orq#760 | f85b180 |\nResultado: OK\n")
	check("S1 R5: orq#760 não libera orq#76", 1, "sha_ausente", Opcoes{Arquivo: prefixo, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})
	check("S1 R5: orq#760 libera orq#760", 0, "ok", Opcoes{Arquivo: prefixo, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/760"})

	// 18. Outra organização
	outraOrg := gravar("outra_org.md", "# Entrega R1\n| PR | SHA Head | Versão |\n| --- | --- | --- |\n| https://github.com/Outro/orq/pull/76 | f85b180 | 3 |\nResultado: OK\n")
	check("S1 R6: Outro/orq não libera BasisTI/orq", 1, "sha_ausente", Opcoes{Arquivo: outraOrg, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})
	resOrg := check("S1 R6: Outro/orq libera com mesma org", 0, "ok", Opcoes{Arquivo: outraOrg, Rodada: 1, SHA: "f85b180", PR: "https://github.com/Outro/orq/pull/76"})
	if resOrg.VersaoEncontrada == nil || *resOrg.VersaoEncontrada != 3 {
		t.Fatalf("esperava versao_encontrada=3, veio %+v", resOrg.VersaoEncontrada)
	}

	// 19. Texto outra PR
	textoOutra := gravar("texto_outra_pr.md", "# Entrega R1\nPR: skills#76\nSHA: f85b180\nResultado: OK\n")
	check("S1 R6: texto skills#76 não libera BasisTI/orq#76", 1, "pr_divergente", Opcoes{Arquivo: textoOutra, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})

	// 20. Tabela de operações com '32 hex' não contamina versao_encontrada
	prose32 := gravar("prose_32hex.md", "# Relatório R6\n\n| Repositório | PR | SHA Head |\n| --- | --- | --- |\n| BasisTI/orq | https://github.com/BasisTI/orq/pull/78 | `40ca1dc529a9754dfcd083615e26c8164c2c1793` |\n\n## Contrato de operações\n| Operação | Identidade obrigatória |\n| --- | --- |\n| `AtualizarRetomada` | `token_envio` (32 hex), `versao_entrega` |\n\nEvidências: todos os testes passaram.\n")
	res32 := check("S1 R7: 32 hex não contamina versão", 0, "ok", Opcoes{
		Arquivo: prose32, Rodada: 6, PR: "https://github.com/BasisTI/orq/pull/78", SHA: "40ca1dc529a9754dfcd083615e26c8164c2c1793",
	})
	if res32.VersaoEncontrada != nil {
		t.Fatalf("esperava versao_encontrada ausente, veio %d", *res32.VersaoEncontrada)
	}

	// 21. Múltiplas linhas pareiam (SHA, Versão) por linha
	mult := gravar("multiplas.md", "# Entrega R1\n| PR | SHA Head | Versão |\n| --- | --- | --- |\n| https://github.com/BasisTI/orq/pull/78 | aaaaaaa1111111 | 1 |\n| https://github.com/BasisTI/orq/pull/78 | bbbbbbb2222222 | 2 |\nResultado: OK\n")
	resM2 := check("S1 R7: múltiplas linhas pareiam versão", 0, "ok", Opcoes{
		Arquivo: mult, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/78", SHA: "bbbbbbb2222222",
	})
	if resM2.VersaoEncontrada == nil || *resM2.VersaoEncontrada != 2 {
		t.Fatalf("esperava versao_encontrada=2, veio %+v", resM2.VersaoEncontrada)
	}

	// 22. Múltiplos blocos textuais PR:/SHA:
	campos := gravar("campos.md", "# Entrega R1\nPR: https://github.com/BasisTI/orq/pull/78\nSHA: aaaaaaa1111111\nPR: https://github.com/BasisTI/skills/pull/101\nSHA: bbbbbbb2222222\nResultado: OK\n")
	check("S1 R7: blocos textuais não misturam skills em orq", 1, "sha_divergente", Opcoes{Arquivo: campos, Rodada: 1, SHA: "bbbbbbb2222222", PR: "https://github.com/BasisTI/orq/pull/78"})
	check("S1 R7: blocos textuais aceitam SHA do próprio bloco", 0, "ok", Opcoes{Arquivo: campos, Rodada: 1, SHA: "aaaaaaa1111111", PR: "https://github.com/BasisTI/orq/pull/78"})

	// 23. Forja diferente
	forja := gravar("forja.md", "# Entrega R1\n| PR | SHA Head | Versão |\n| --- | --- | --- |\n| https://gitlab.exemplo/BasisTI/orq/-/merge_requests/78 | aaaaaaa1111111 | 1 |\nResultado: OK\n")
	check("S1 R7: MR GitLab não libera PR GitHub", 1, "sha_ausente", Opcoes{Arquivo: forja, Rodada: 1, SHA: "aaaaaaa1111111", PR: "https://github.com/BasisTI/orq/pull/78"})

	// 24. Versões conflitantes nas duas ordens
	amb13 := gravar("ambigua_13.md", "# Entrega R1\n| PR | SHA Head | Versão |\n| --- | --- | --- |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | 1 |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | 3 |\nResultado: OK\n")
	amb31 := gravar("ambigua_31.md", "# Entrega R1\n| PR | SHA Head | Versão |\n| --- | --- | --- |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | 3 |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | 1 |\nResultado: OK\n")
	check("S1 R8: versao_ambigua 1,3", 1, "versao_ambigua", Opcoes{Arquivo: amb13, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})
	check("S1 R8: versao_ambigua 3,1", 1, "versao_ambigua", Opcoes{Arquivo: amb31, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})

	// 25. Versão inválida v0
	v0 := gravar("v0.md", "# Entrega R1\n| PR | SHA Head | Versão |\n| --- | --- | --- |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | v0 |\nResultado: OK\n")
	check("S1 R8: v0 -> versao_invalida", 1, "versao_invalida", Opcoes{Arquivo: v0, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})

	// 26. Bloco textual com Versão conflitante
	tAmb13 := gravar("texto_amb_13.md", "# Entrega R1\nPR: https://github.com/BasisTI/orq/pull/76\nSHA: f85b180\nVersão: 1\nVersão: 3\nResultado: OK\n")
	tAmb31 := gravar("texto_amb_31.md", "# Entrega R1\nPR: https://github.com/BasisTI/orq/pull/76\nSHA: f85b180\nVersão: 3\nVersão: 1\nResultado: OK\n")
	check("S1 R9: bloco textual Versão 1/3", 1, "versao_ambigua", Opcoes{Arquivo: tAmb13, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})
	check("S1 R9: bloco textual Versão 3/1", 1, "versao_ambigua", Opcoes{Arquivo: tAmb31, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})

	// 27. Colunas equivalentes Versão | Version conflitantes
	cols13 := gravar("cols_13.md", "# Entrega R1\n| PR | SHA Head | Versão | Version |\n| --- | --- | --- | --- |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | 1 | 3 |\nResultado: OK\n")
	cols31 := gravar("cols_31.md", "# Entrega R1\n| PR | SHA Head | Versão | Version |\n| --- | --- | --- | --- |\n| https://github.com/BasisTI/orq/pull/76 | f85b180 | 3 | 1 |\nResultado: OK\n")
	check("S1 R10: colunas Versão=1 Version=3", 1, "versao_ambigua", Opcoes{Arquivo: cols13, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})
	check("S1 R10: colunas Versão=3 Version=1", 1, "versao_ambigua", Opcoes{Arquivo: cols31, Rodada: 1, SHA: "f85b180", PR: "https://github.com/BasisTI/orq/pull/76"})

	// 28. S1 R11: cabeçalhos conflitantes de PR e SHA
	r11PR1 := gravar("r11_pr1.md", "# Relatório R1\nRodada: 1\n\n| PR | Pull Request | SHA Head | Versão |\n|---|---|---|---|\n| orq#76 | skills#76 | f85b180 | 3 |\n\n## Evidências\n- ok\n")
	r11PR2 := gravar("r11_pr2.md", "# Relatório R1\nRodada: 1\n\n| PR | Pull Request | SHA Head | Versão |\n|---|---|---|---|\n| skills#76 | orq#76 | f85b180 | 3 |\n\n## Evidências\n- ok\n")
	check("S1 R11: PR/Pull Request conflitantes 1", 1, "pr_ambigua", Opcoes{Arquivo: r11PR1, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})
	check("S1 R11: PR/Pull Request conflitantes 2", 1, "pr_ambigua", Opcoes{Arquivo: r11PR2, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})

	r11SHA1 := gravar("r11_sha1.md", "# Relatório R1\nRodada: 1\n\n| PR | SHA Head | SHA Head | Versão |\n|---|---|---|---|\n| orq#76 | f85b180 | aabbccd | 3 |\n\n## Evidências\n- ok\n")
	r11SHA2 := gravar("r11_sha2.md", "# Relatório R1\nRodada: 1\n\n| PR | SHA Head | SHA Head | Versão |\n|---|---|---|---|\n| orq#76 | aabbccd | f85b180 | 3 |\n\n## Evidências\n- ok\n")
	check("S1 R11: duas colunas SHA conflitantes 1", 1, "sha_ambiguo", Opcoes{Arquivo: r11SHA1, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})
	check("S1 R11: duas colunas SHA conflitantes 2", 1, "sha_ambiguo", Opcoes{Arquivo: r11SHA2, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})

	r11OK := gravar("r11_ok.md", "# Relatório R1\nRodada: 1\n\n| PR | Pull Request | SHA Head | Versão |\n|---|---|---|---|\n| https://github.com/BasisTI/orq/pull/76 | https://github.com/basisti/orq/pull/76 | f85b180 | 3 |\n\n## Evidências\n- ok\n")
	check("S1 R11: caixa distinta aceita", 0, "ok", Opcoes{Arquivo: r11OK, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})

	// 29. S1 R12: número abreviado em coluna equivalente
	for i, par := range []string{"orq#76 | #77", "#77 | orq#76", "orq#76 | 77", "77 | orq#76"} {
		p := gravar(fmt.Sprintf("r12_num_%d.md", i), fmt.Sprintf("# Relatório R1\nRodada: 1\n\n| PR | Pull Request | SHA Head | Versão |\n|---|---|---|---|\n| %s | f85b180 | 3 |\n\n## Evidências\n- ok\n", par))
		check("S1 R12: "+par, 1, "pr_ambigua", Opcoes{Arquivo: p, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})
	}
	r12NumOK := gravar("r12_num_ok.md", "# Relatório R1\nRodada: 1\n\n| PR | Pull Request | SHA Head | Versão |\n|---|---|---|---|\n| orq#76 | #76 | f85b180 | 3 |\n\n## Evidências\n- ok\n")
	check("S1 R12: orq#76 e #76 coerentes", 0, "ok", Opcoes{Arquivo: r12NumOK, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})

	// 30. S1 R12: dois SHAs no bloco textual, mesma linha, cruzado, porta :443
	for i, shas := range [][2]string{{"f85b180", "aabbccd"}, {"aabbccd", "f85b180"}} {
		p := gravar(fmt.Sprintf("r12_bloco_%d.md", i), fmt.Sprintf("# Entrega R1\nRodada: 1\nPR: https://github.com/BasisTI/orq/pull/76\nSHA: %s\nSHA: %s\nVersão: 3\nResultado: OK\n", shas[0], shas[1]))
		check("S1 R12 bloco", 1, "sha_ambiguo", Opcoes{Arquivo: p, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})
	}
	r12Linha := gravar("r12_linha.md", "# Entrega R1\nRodada: 1\nPR: https://github.com/BasisTI/orq/pull/76\nSHA: f85b180 aabbccd\nVersão: 3\nResultado: OK\n")
	check("S1 R12 mesma linha", 1, "sha_ambiguo", Opcoes{Arquivo: r12Linha, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})

	r12Cruz := gravar("r12_cruz.md", "# Entrega R1\nRodada: 1\n| PR | SHA Head | Versão |\n|---|---|---|\n| orq#76 | f85b180 | 3 |\nPR: https://github.com/BasisTI/orq/pull/76\nSHA: aabbccd\nResultado: OK\n")
	check("S1 R12 cruzado", 1, "sha_ambiguo", Opcoes{Arquivo: r12Cruz, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})

	r12OK := gravar("r12_ok.md", "# Entrega R1\nRodada: 1\nPR: https://github.com/BasisTI/orq/pull/76\nSHA: f85b180\nVersão: 3\nResultado: OK\n")
	check("S1 R12 controle", 0, "ok", Opcoes{Arquivo: r12OK, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})
	check("S1/O10 R12 porta :443", 0, "ok", Opcoes{Arquivo: r12OK, Rodada: 1, PR: "https://github.com:443/BasisTI/orq/pull/76", SHA: "f85b180"})

	// S1 R13: coerência em todo o documento
	for _, ordem := range [][2]string{{"f85b180", "aabbccd"}, {"aabbccd", "f85b180"}} {
		for _, formato := range []string{"linhas", "blocos", "misto", "texto"} {
			var sb strings.Builder
			sb.WriteString("# Entrega R1\n")
			switch formato {
			case "linhas", "misto":
				fmt.Fprintf(&sb, "| PR | SHA | Versão |\n|---|---|---|\n| orq#76 | %s | 3 |\n", ordem[0])
			case "blocos", "texto":
				fmt.Fprintf(&sb, "PR: orq#76\nSHA: %s\nVersão: 3\n", ordem[0])
			}
			switch formato {
			case "linhas":
				fmt.Fprintf(&sb, "| https://github.com.:443/BasisTI/orq/pull/76 | %s | 3 |\n", ordem[1])
			case "blocos", "misto":
				fmt.Fprintf(&sb, "PR: orq#76\nVersão: 3\nSHA: %s\n", ordem[1])
			case "texto":
				fmt.Fprintf(&sb, "SHA: %s\n", ordem[1])
			}
			sb.WriteString("Resultado: OK\n")
			p := gravar(fmt.Sprintf("r13_%s_%s.md", formato, ordem[0]), sb.String())
			check("S1 R13 "+formato, 1, "sha_ambiguo", Opcoes{Arquivo: p, PR: "https://github.com/BasisTI/orq/pull/76", SHA: "f85b180"})
			check("S1 R13 sem filtro "+formato, 1, "sha_ambiguo", Opcoes{Arquivo: p, SHA: "f85b180"})
			check("S1 R13 com repo "+formato, 1, "sha_ambiguo", Opcoes{Arquivo: p, Repo: "orq", SHA: "f85b180"})
		}
	}

	docR13 := gravar("r13_dup.md", "# Entrega R1\n| PR | SHA | Versão |\n|---|---|---|\n| orq#76 | f85b180 | 3 |\n| orq#76 | f85b1801 | 3 |\n| skills#76 | aabbccd | 3 |\n| orq#76 | aabbccd | 2 |\nResultado: OK\n")
	check("S1 R13 duplicata compatível", 0, "ok", Opcoes{Arquivo: docR13, PR: "orq#76", SHA: "f85b180"})

	docR13B := gravar("r13_dup_b.md", "# Entrega R1\n| PR | SHA | Versão |\n|---|---|---|\n| orq#76 | f85b180 | 3 |\n| orq#76 | f85b1801 | 3 |\n| skills#76 | aabbccd | 3 |\n| orq#76 | aabbccd | 2 |\nResultado: OK\nPR: skills#76\nVersão: 3\nSHA: aabbccd\n")
	check("S1 R13 tabela alvo e bloco de outra PR", 0, "ok", Opcoes{Arquivo: docR13B, PR: "orq#76", SHA: "f85b180"})

	// S1 R14
	github := "https://github.com/BasisTI/orq/pull/76"
	gitlab := "https://gitlab.basis.com.br/basis/orq/-/merge_requests/76"
	tabela := func(pr, sha string) string {
		return fmt.Sprintf("| PR/MR | SHA Head | Versão |\n|---|---|---|\n| %s | %s | 3 |\n", pr, sha)
	}
	bloco := func(pr, sha string) string {
		return fmt.Sprintf("+ **MR:** %s\n- **SHA:** %s\n- **Versão:** 3\n", pr, sha)
	}
	for idx, curta := range []string{"BasisTI/orq#76", "orq #76", "**BASISTI / orq**  #  076", "orq!76", "`basis/orq ! 76`"} {
		alvo := github
		if strings.Contains(curta, "!") {
			alvo = gitlab
		}
		for _, ordem := range []string{"ab", "ba"} {
			aPR, aSHA := alvo, "f85b180"
			bPR, bSHA := curta, "aabbccd"
			if ordem == "ba" {
				aPR, aSHA, bPR, bSHA = bPR, bSHA, aPR, aSHA
			}
			for _, formato := range []string{"linhas", "blocos", "tabela-texto", "texto-tabela"} {
				var sb strings.Builder
				sb.WriteString("# Entrega R1\n")
				switch formato {
				case "linhas":
					sb.WriteString(tabela(aPR, aSHA))
					fmt.Fprintf(&sb, "| %s | %s | 3 |\n", bPR, bSHA)
				case "blocos":
					sb.WriteString(bloco(aPR, aSHA))
					sb.WriteString(bloco("skills#101", "7c2806f"))
					sb.WriteString(bloco(bPR, bSHA))
				case "tabela-texto":
					sb.WriteString(tabela(aPR, aSHA))
					sb.WriteString(bloco(bPR, bSHA))
				case "texto-tabela":
					sb.WriteString(bloco(aPR, aSHA))
					sb.WriteString(tabela(bPR, bSHA))
				}
				sb.WriteString("Resultado: OK\n")
				p := gravar(fmt.Sprintf("r14_%d_%s_%s.md", idx, ordem, formato), sb.String())
				check(fmt.Sprintf("S1 R14 %s %s %s", formato, ordem, curta), 1, "sha_ambiguo", Opcoes{Arquivo: p, PR: alvo, SHA: "f85b180"})
			}
		}
	}

	entrega := func(nome, corpo string) string {
		return gravar(nome, "# Entrega R1\n"+corpo+"\nResultado: OK\n")
	}

	pSkills := entrega("r14_skills.md", tabela("skills#101", "7c2806f"))
	check("S1 R14 alvo qualificado filtra outra PR", 1, "sha_ausente", Opcoes{Arquivo: pSkills, PR: "BasisTI/orq#76", SHA: "7c2806f"})

	for _, alvoInv := range []string{"", "???", "org/repo#0", "orq#76 e skills#101", github + "abc"} {
		check("S1 R14 alvo inválido "+alvoInv, 2, "pr_esperada_invalida", Opcoes{Arquivo: pSkills, PR: alvoInv, PRInformada: true, SHA: "7c2806f"})
	}

	for i, ref := range []string{"???", "orq#76 / skills#101", fmt.Sprintf("[skills#101](%s)", github)} {
		p := entrega(fmt.Sprintf("r14_cel_%d.md", i), tabela(ref, "f85b180"))
		check("S1 R14 célula ambígua "+ref, 1, "pr_ambigua", Opcoes{Arquivo: p, PR: github, SHA: "f85b180"})
	}

	pBlkInv := entrega("r14_blkinv.md", "PR: skills#101\nSHA: 7c2806f\nPR: ???\nSHA: f85b180")
	check("S1 R14 bloco inválido não herda PR", 1, "pr_ambigua", Opcoes{Arquivo: pBlkInv, PR: "skills#101", SHA: "7c2806f"})

	for i, linha := range []string{github + " | BasisTI/skills#101", "BasisTI/skills#101 | " + github} {
		p := entrega(fmt.Sprintf("r14_div_%d.md", i), fmt.Sprintf("| PR | Pull Request | SHA |\n|---|---|---|\n| %s | f85b180 |", linha))
		check("S1 R14 colunas divergentes com org", 1, "pr_ambigua", Opcoes{Arquivo: p, PR: github, SHA: "f85b180"})
	}

	pIndep := entrega("r14_indep.md", "PR: https://github.com/BasisTI/orq/pull/76\nVersão: 3\nSHA: f85b180\nPR: skills#101\nSHA: 7c2806f\nPR: BasisTI/orq#76\nVersão: 3\nSHA: aabbccd")
	check("S1 R14 blocos independentes --pr", 1, "sha_ambiguo", Opcoes{Arquivo: pIndep, PR: "BasisTI/orq#76", SHA: "f85b180"})
	check("S1 R14 blocos independentes --repo", 1, "sha_ambiguo", Opcoes{Arquivo: pIndep, Repo: "orq", SHA: "f85b180"})
	check("S1 R14 blocos independentes sem filtro", 1, "sha_ambiguo", Opcoes{Arquivo: pIndep, SHA: "f85b180"})

	pSub := entrega("r14_sub.md", "| Repo | MR | SHA | Versão |\n|---|---|---|---|\n| grupo/sub/orq | ! 76 | f85b180 | 3 |\n| outro/sub/orq | !76 | aabbccd | 3 |")
	check("S1 R14 subgrupos e número separado", 0, "ok", Opcoes{Arquivo: pSub, PR: "grupo/sub/orq !76", SHA: "f85b180"})
	check("S1 R14 duas organizações com alvo incompleto", 1, "pr_ambigua", Opcoes{Arquivo: pSub, PR: "orq!76", SHA: "f85b180"})

	pProsa := entrega("r14_prosa.md", "| PR | SHA | Versão |\n|---|---|---|\n| BasisTI/orq#76 | f85b180 | 3 |\n| Outro/orq#76 | aabbccd | 3 |\n| BasisTI/orq#77 | aabbccd | 3 |\n| BasisTI/orq#76 | aabbccd | 2 |\nPR: [orq #76](https://github.com/BasisTI/orq/pull/76)\nSHA: f85b1801\nVersão: 3\nA PR BasisTI/orq #76 tinha SHA: aabbccd na revisão anterior.\nEm prosa, MR: orq!76 e SHA: aabbccd.")
	check("S1 R14 outra org, PR, versão e prosa", 0, "ok", Opcoes{Arquivo: pProsa, PR: github, SHA: "f85b180"})
	check("S1 R14 filtro por org distinta", 0, "ok", Opcoes{Arquivo: pProsa, PR: "Outro/orq # 76", SHA: "aabbccd"})

	pVers := entrega("r14_vers.md", "PR: BasisTI/orq#76\nVersão: 1\nSHA: aabbccd\nVersão: 3\nSHA: f85b180")
	check("S1 R14 versões explícitas com SHAs próprios no texto", 0, "ok", Opcoes{Arquivo: pVers, PR: github, SHA: "f85b180"})

	pGL := entrega("r14_gl.md", "MR: basis/orq!76\nSHA: f85b180\nVersão: 3\nMR: outro/orq!76\nSHA: aabbccd\nVersão: 3")
	check("S1 R14 MR GitLab outro grupo", 0, "ok", Opcoes{Arquivo: pGL, PR: gitlab, SHA: "f85b180"})

	pSemBarra := entrega("r14_sembarra.md", "PR | SHA | Versão\n---|---|---\nBasisTI/orq#76 | f85b180 | 3\nPR # 076 | aabbccd | 3")
	check("S1 R14 tabela sem barras externas e número com prefixo", 1, "sha_ambiguo", Opcoes{Arquivo: pSemBarra, PR: github, SHA: "f85b180"})

	pItalico := entrega("r14_italico.md", "PR: orq#76\nSHA: f85b180\nVersão: 3\n- _Pull Request_: _BasisTI/orq #76_\n- _Versão_: 3\n- _SHA_: aabbccd")
	check("S1 R14 campos em itálico", 1, "sha_ambiguo", Opcoes{Arquivo: pItalico, PR: github, SHA: "f85b180"})

	pSublinhado := entrega("r14_subl.md", "PR: orq#76\nVersão: 3\nSHA: f85b180\nPR: outro__grupo/orq#76\nVersão: 3\nSHA: aabbccd")
	check("S1 R14 sublinhados internos fazem parte do nome", 0, "ok", Opcoes{Arquivo: pSublinhado, PR: "outrogrupo/orq#76", SHA: "f85b180"})

	pSemEsp := entrega("r14_semesp.md", "PR: orq#76\nVersão: 3\nSHA: f85b180\nPR: repo#1\nVersão: 1\nSHA: bbbbbbb\n-PR: BasisTI/orq#76\n-SHA: aabbccd\n-Versão: 3")
	check("S1 R14 marcadores sem espaço", 1, "sha_ambiguo", Opcoes{Arquivo: pSemEsp, PR: github, SHA: "f85b180"})

	check("S1 R14 alvo ausente mesmo sem --sha", 1, "sha_ausente", Opcoes{Arquivo: pSkills, PR: github})

	pColVazia := entrega("r14_colvazia.md", tabela("", "f85b180"))
	check("S1 R14 coluna de PR sem identidade", 1, "pr_ambigua", Opcoes{Arquivo: pColVazia, PR: github, SHA: "f85b180"})

	pLinkTab := entrega("r14_linktab.md", "PR: orq#76\nVersão: 3\nSHA: f85b180\n| PR | SHA | Versão |\n|---|---|---|\n| [orq #76](https://github.com/BasisTI/orq/pull/76/files) | aabbccd | 3 |")
	check("S1 R14 texto e link de tabela", 1, "sha_ambiguo", Opcoes{Arquivo: pLinkTab, PR: github, SHA: "f85b180"})

	pComb := entrega("r14_comb.md", "PR: orq#76\nSHA: f85b180\nVersão: 3\nPR: skills#101\nSHA: 7c2806f\n**PR / MR:** BasisTI/orq#76\nVersão: 3\nSHA: aabbccd")
	check("S1 R14 campo combinado encerra PR anterior", 1, "sha_ambiguo", Opcoes{Arquivo: pComb, PR: github, SHA: "f85b180"})

	pOutraCol := entrega("r14_outracol.md", "| PR | SHA | Versão | Origem |\n|---|---|---|---|\n| orq#76 | f85b180 | 3 | envio |\n| BasisTI/orq#76 | aabbccd | 3 | head |")
	check("S1 R14 dado de outra coluna não inicia tabela", 1, "sha_ambiguo", Opcoes{Arquivo: pOutraCol, PR: github, SHA: "f85b180"})

	pSublRepo := entrega("r14_sublrepo.md", "PR: a__b/orq#76\nSHA: f85b180\nVersão: 3\nPR: ab/orq#76\nSHA: aabbccd\nVersão: 3")
	check("S1 R14 grupo com sublinhados e filtro qualificado", 0, "ok", Opcoes{Arquivo: pSublRepo, Repo: "a__b/orq", SHA: "f85b180"})

	pProsaTab := entrega("r14_prosatab.md", "| PR | SHA | Versão |\n|---|---|---|\n| orq#76 | f85b180 | 3 |\n## Evidências\nO texto cita BasisTI/orq#76, orq #76, MR: orq!76 e SHA: aabbccd.\n| Observação | Exemplo |\n|---|---|\n| PR: orq #76 | SHA: aabbccd |")
	check("S1 R14 menções em prosa e tabela sem coluna de entrega", 0, "ok", Opcoes{Arquivo: pProsaTab, PR: github, SHA: "f85b180"})
}

func TestValidarRegressoesR2(t *testing.T) {
	dir := t.TempDir()
	gravar := func(nome, conteudo string) string {
		t.Helper()
		p := filepath.Join(dir, nome)
		if err := os.WriteFile(p, []byte(conteudo), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	check := func(nome string, espRC int, espMotivo string, opts Opcoes) {
		t.Helper()
		res, rc := Validar(opts)
		if rc != espRC || res.Motivo != espMotivo {
			t.Fatalf("%s: rc=%d (esp %d) motivo=%q (esp %q) res=%+v", nome, rc, espRC, res.Motivo, espMotivo, res)
		}
	}

	// Bloqueante R1: relatório no formato worker com SHA antes de `- **Entrega:** [orq#110](...)`
	// não pode passar como entrega da PR 117 (com ou sem --sha).
	rel110 := gravar("entrega_110.md", `# Relatório da rodada — Implementação R1 · orq #180

Rodada: 1
SHA: 411573a551b5a79cdd3f427c6f743ea13377385c

- **Resultado:** entregue
- **Entrega:** [orq#110](https://github.com/BasisTI/orq/pull/110) (`+"`https://github.com/BasisTI/orq/pull/110`"+`, base `+"`TG-159`"+` em `+"`6f0dd0204edf2ce2c1b650d76ae9b40df545858f`"+`), SHA `+"`411573a551b5a79cdd3f427c6f743ea13377385c`"+`

## Evidências
- Todos os testes passaram.
`)
	check("R2 bloqueante: entrega PR 110 rejeitada para PR 117 sem --sha", 1, "pr_divergente", Opcoes{
		Arquivo: rel110, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true,
	})
	check("R2 bloqueante: entrega PR 110 rejeitada para PR 117 com --sha", 1, "pr_divergente", Opcoes{
		Arquivo: rel110, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true, SHA: "411573a",
	})
	check("R2 bloqueante: entrega PR 110 aceita para PR 110", 0, "ok", Opcoes{
		Arquivo: rel110, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/110", PRInformada: true, SHA: "411573a",
	})

	// Bloqueante R1 variante curta: SHA antes de Entrega apontando para orq#116, pedindo #117
	rel116 := gravar("entrega_116.md", "# Relatório R1\nRodada: 1\nSHA: 8eb0a07\n- **Entrega:** [BasisTI/orq#116](https://github.com/BasisTI/orq/pull/116)\nTestes: ok\n")
	check("R2 bloqueante: orq#116 rejeitada para #117", 1, "pr_divergente", Opcoes{
		Arquivo: rel116, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true, SHA: "8eb0a07",
	})
	check("R2 bloqueante: orq#116 aceita para #116", 0, "ok", Opcoes{
		Arquivo: rel116, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/116", PRInformada: true, SHA: "8eb0a07",
	})

	// Entrega ambígua (duas PRs conflitantes no mesmo campo Entrega)
	relAmb := gravar("entrega_amb.md", "# Relatório R1\nRodada: 1\nSHA: 8eb0a07\n- **Entrega:** [orq#116](https://github.com/BasisTI/orq/pull/116) e [orq#117](https://github.com/BasisTI/orq/pull/117)\nTestes: ok\n")
	check("R2 bloqueante: Entrega com duas PRs conflitantes é pr_ambigua", 1, "pr_ambigua", Opcoes{
		Arquivo: relAmb, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true, SHA: "8eb0a07",
	})

	// Referência em prosa fora de Entrega não invalida entrega válida
	relProsa := gravar("entrega_prosa.md", "# Relatório R1\nRodada: 1\nSHA: 8eb0a07\n- **Entrega:** [BasisTI/orq#117](https://github.com/BasisTI/orq/pull/117)\n## Evidências\n- A PR anterior [orq#110](https://github.com/BasisTI/orq/pull/110) segue intacta.\n")
	check("R2 bloqueante: menção de outra PR em prosa preservada", 0, "ok", Opcoes{
		Arquivo: relProsa, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true, SHA: "8eb0a07",
	})

	// Menor R1: colunas auxiliares ("Aprovação", "PR anterior") não devem casar reColID
	tabAprov := gravar("tab_aprovacao.md", "# Relatório R1\nRodada: 1\n| PR | SHA | Aprovação |\n|---|---|---|\n| orq#117 | 8eb0a07 | sim |\nTestes: ok\n")
	check("R2 menor: coluna auxiliar Aprovação não invalida tabela", 0, "ok", Opcoes{
		Arquivo: tabAprov, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true, SHA: "8eb0a07",
	})

	tabAnterior := gravar("tab_pr_anterior.md", "# Relatório R1\nRodada: 1\n| PR | SHA | PR anterior |\n|---|---|---|\n| orq#117 | 8eb0a07 | orq#116 |\nTestes: ok\n")
	check("R2 menor: coluna auxiliar PR anterior não invalida tabela", 0, "ok", Opcoes{
		Arquivo: tabAnterior, Rodada: 1, PR: "https://github.com/BasisTI/orq/pull/117", PRInformada: true, SHA: "8eb0a07",
	})
}
