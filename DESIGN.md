---
name: orq Central web v2
description: Fila de trabalho clara e fria em basis-interno (navy, laranja só de marca), lida de cima para baixo.
colors:
  base-100: "#FFFFFF"
  base-200: "#EDF1F5"
  base-300: "#D3DAE2"
  base-content: "#1B2A38"
  primary: "#0A2E5C"
  primary-content: "#FFFFFF"
  navy: "#071A2E"
  laranja: "#F68B1F"
  laranja-texto: "#B35A00"
  info: "#0A6E9E"
  success: "#137547"
  warning: "#8F5A00"
  error: "#B3261E"
  texto-secundario: "#2B3A48"
  contorno-controle: "#66768A"
  placeholder: "#5B6B7A"
  selo-ok-fundo: "#E1F1E8"
  selo-ok-texto: "#0E5C38"
  selo-erro-fundo: "#FBE6E3"
  selo-erro-texto: "#9C1F18"
  selo-aviso-fundo: "#FBEFD6"
  selo-aviso-texto: "#7A4D00"
  selo-info-fundo: "#E0EEF6"
  selo-info-texto: "#0A5E88"
  selo-marca-fundo: "#E2E9F2"
  selo-neutro-fundo: "#E8EDF2"
  tom-0: "#2B6CB0"
  tom-1: "#B7791F"
  tom-2: "#2F855A"
  tom-3: "#9B2C86"
  tom-neutro: "#C8D3DF"
  chip-0-fundo: "#EBF3FB"
  chip-0-texto: "#1A4977"
  chip-0-borda: "#C6DCF2"
  chip-1-fundo: "#FBF3E4"
  chip-1-texto: "#744A0B"
  chip-1-borda: "#EBD4A7"
  chip-2-fundo: "#E7F5EE"
  chip-2-texto: "#165A38"
  chip-2-borda: "#BEE2CE"
  chip-3-fundo: "#F8EAF5"
  chip-3-texto: "#6D1B5D"
  chip-3-borda: "#E4C1DD"
  limite-mr-fundo: "#EEEAF7"
  limite-mr-texto: "#483182"
  limite-mr-borda: "#D2C7EC"
  limite-merge-fundo: "#E0EEF6"
  limite-merge-texto: "#0A4F75"
  limite-merge-borda: "#BCD9EA"
typography:
  display:
    fontFamily: "Inter Tight, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1.45rem"
    fontWeight: 700
    lineHeight: 1.2
    letterSpacing: "-0.01em"
  title:
    fontFamily: "Inter Tight, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1.05rem"
    fontWeight: 700
    lineHeight: 1.25
    letterSpacing: "-0.01em"
  wordmark:
    fontFamily: "Inter Tight, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1.4rem"
    fontWeight: 700
    lineHeight: 1.45
    letterSpacing: "-0.02em"
  body:
    fontFamily: "Carlito, Calibri, ui-sans-serif, system-ui, sans-serif"
    fontSize: "1rem"
    fontWeight: 400
    lineHeight: 1.45
  label:
    fontFamily: "Carlito, Calibri, ui-sans-serif, system-ui, sans-serif"
    fontSize: "0.8rem"
    fontWeight: 700
    lineHeight: 1.2
rounded:
  selector: "0.25rem"
  field: "0.375rem"
  box: "0.5rem"
  pill: "9999px"
spacing:
  xs: "0.35rem"
  sm: "0.6rem"
  md: "1rem"
  lg: "1.5rem"
  pagina-celular: "16px"
  pagina-larga: "24px"
components:
  cabecalho:
    backgroundColor: "{colors.navy}"
    textColor: "#FFFFFF"
    height: "3.5rem"
  aba-ativa:
    backgroundColor: "{colors.base-100}"
    textColor: "{colors.navy}"
    height: "3rem"
    padding: "0 0.85rem"
  aba-contagem:
    backgroundColor: "{colors.base-200}"
    rounded: "{rounded.pill}"
    padding: "0 0.5rem"
  aba-contagem-aviso:
    backgroundColor: "{colors.warning}"
    textColor: "#FFFFFF"
    rounded: "{rounded.pill}"
  situacao:
    backgroundColor: "{colors.base-100}"
    rounded: "{rounded.box}"
    padding: "0.75rem 1rem"
  onda:
    backgroundColor: "{colors.base-100}"
    rounded: "{rounded.box}"
    padding: "0.72rem 0.9rem"
  onda-filete-0:
    backgroundColor: "{colors.tom-0}"
    width: "4px"
  onda-filete-1:
    backgroundColor: "{colors.tom-1}"
    width: "4px"
  onda-filete-2:
    backgroundColor: "{colors.tom-2}"
    width: "4px"
  onda-filete-3:
    backgroundColor: "{colors.tom-3}"
    width: "4px"
  onda-filete-neutro:
    backgroundColor: "{colors.tom-neutro}"
    width: "4px"
  proj-chip-0:
    backgroundColor: "{colors.chip-0-fundo}"
    textColor: "{colors.chip-0-texto}"
    rounded: "{rounded.pill}"
    padding: "0.12rem 0.48rem"
  proj-chip-1:
    backgroundColor: "{colors.chip-1-fundo}"
    textColor: "{colors.chip-1-texto}"
    rounded: "{rounded.pill}"
    padding: "0.12rem 0.48rem"
  proj-chip-2:
    backgroundColor: "{colors.chip-2-fundo}"
    textColor: "{colors.chip-2-texto}"
    rounded: "{rounded.pill}"
    padding: "0.12rem 0.48rem"
  proj-chip-3:
    backgroundColor: "{colors.chip-3-fundo}"
    textColor: "{colors.chip-3-texto}"
    rounded: "{rounded.pill}"
    padding: "0.12rem 0.48rem"
  onda-lim-mr:
    backgroundColor: "{colors.limite-mr-fundo}"
    textColor: "{colors.limite-mr-texto}"
    rounded: "{rounded.selector}"
    padding: "0.08rem 0.48rem"
  onda-lim-merge:
    backgroundColor: "{colors.limite-merge-fundo}"
    textColor: "{colors.limite-merge-texto}"
    rounded: "{rounded.selector}"
    padding: "0.08rem 0.48rem"
  selo:
    backgroundColor: "{colors.selo-neutro-fundo}"
    textColor: "{colors.texto-secundario}"
    rounded: "{rounded.selector}"
    padding: "0.2rem 0.55rem"
    height: "1.5rem"
  selo-aviso-forte:
    backgroundColor: "{colors.warning}"
    textColor: "#FFFFFF"
    rounded: "{rounded.selector}"
  selo-erro:
    backgroundColor: "{colors.selo-erro-fundo}"
    textColor: "{colors.selo-erro-texto}"
    rounded: "{rounded.selector}"
  selo-info:
    backgroundColor: "{colors.selo-info-fundo}"
    textColor: "{colors.selo-info-texto}"
    rounded: "{rounded.selector}"
  selo-ok:
    backgroundColor: "{colors.selo-ok-fundo}"
    textColor: "{colors.selo-ok-texto}"
    rounded: "{rounded.selector}"
  selo-aviso:
    backgroundColor: "{colors.selo-aviso-fundo}"
    textColor: "{colors.selo-aviso-texto}"
    rounded: "{rounded.selector}"
  opcao:
    backgroundColor: "{colors.base-100}"
    rounded: "{rounded.field}"
    padding: "0.7rem 0.8rem"
    height: "3rem"
  botao:
    height: "2.75rem"
    rounded: "{rounded.field}"
  toast:
    backgroundColor: "{colors.navy}"
    textColor: "#FFFFFF"
    rounded: "{rounded.field}"
    padding: "0.7rem 1rem"
---

# Design System: orq Central web v2

<!-- impeccable:design-map -->
Name: orq Central web v2
Colors: primary: primary #0A2E5C; secondary: laranja #F68B1F; tertiary: warning #8F5A00; neutral: base-200 #EDF1F5; primary: navy #071A2E
Fonts: Inter Tight (display, title, wordmark); Carlito (body, label)
Spacing: xs 0.35rem, sm 0.6rem, md 1rem, lg 1.5rem, pagina-celular 16px, pagina-larga 24px
Radius: selector 0.25rem, field 0.375rem, box 0.5rem, pill 9999px
North Star: "A fila de trabalho"
Don't:
- Don't pôr cartão dentro de cartão; separe por filete de 1px.
- Don't usar kicker/eyebrow acima de títulos.
- Don't usar sombra ou gradiente decorativos; a sombra do toast é a única, por flutuar.
- Don't usar fonte do sistema como voz de título.
- Don't transmitir estado só por cor, nem usar a cor do projeto fora do ponto, do chip e do filete lateral da onda, nem passar de 4 tons.
- Don't pôr estado no filete lateral da onda: ele é do projeto; o estado vai nos selos de sinal.
- Don't usar texto laranja `#F68B1F` nem esmaecer texto abaixo de 70%.
- Don't mostrar nome, pane ou workspace do Herdr; don't mostrar dado vencido como atual.
- Don't pôr o banner em tela com dados, nem o banner escuro; don't pôr cartão (nem o creme) atrás do banner.
- Don't trocar o que está aberto ou digitado na atualização de 30 s.
Do:
- Do manter o estado inteiro na barra da onda fechada; o que depende da pessoa sobe para a frente.
- Do colorir o filete lateral de 4px do cartão da onda com o tom do primeiro projeto listado (`tom-0..3`, o mesmo do ponto e do chip `.proj-chip-0..3`); sem projeto, `tom-neutro`.
- Do marcar o limite da onda com `.onda-lim-merge` (azul, autoriza merge) ou `.onda-lim-mr` (lilás, para antes do merge), sempre com o texto `até …`.
- Do calar o que se repete em toda linha: selo de dono só com onda de outra pessoa à vista, máquina como marcador compacto na barra, um `vencido` por US, legenda `Como ler` recolhida e só com os selos da tela.
- Do usar selo com texto (e ícone, quando cabe) para todo estado; tracejado para desconhecido e sem estado; relógio e "vencido" para dado velho.
- Do usar o mesmo vocabulário em todo lugar: "pipeline falhou", "MR pronta", "esperam você".
- Do ordenar as ondas por atenção e dizê-lo numa nota; estados do agente em português com o código no `title`.
- Do marcar a aba ativa por `aria-current="page"`.
- Do usar laranja só em marca, aba ativa e foco; `#B35A00` onde o laranja tocar texto ou anel.
- Do manter esmaecido ≥70%, contorno de controle ≥3:1 (`#66768A`) e placeholder `#5B6B7A`.
- Do dar às ações alvo de 44px ou mais.
- Do confirmar a resposta no lugar (item fechado + toast), nunca em modal.
Map: internal/web/frontend/input.css
Map: internal/web/tmpl/
Map: docs/central-web-v2.md
Full: .impeccable/design-full.md (read a section when you need its detail)
