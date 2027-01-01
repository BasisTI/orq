# Herdr Desktop (`herdr-core` / `hc`) no `orq`

Este guia documenta a operação do `orq` com o **Herdr Desktop** (`herdr-app` + `herdr-core`/`hc >= 0.1.23`), mantendo o `herdr` CLI/TUI em *maintenance mode* (US `#159`).

## Instalação inicial (sem Go nem plugin da TUI)

As releases do `orq` publicam binários estáticos (`CGO_ENABLED=0`) para `linux/amd64` e `linux/arm64` com arquivo `SHA256SUMS` via `.github/workflows/release.yml`:

```bash
sh scripts/install.sh
```

O instalador valida arquitetura e checksum SHA-256 antes de instalar `~/.local/bin/orq` e cria `~/.config/orq/orq.env` com permissão `0600`.

### Precedência de `orq.env`

1. Variáveis do processo;
2. `$XDG_CONFIG_HOME/orq/orq.env` (`~/.config/orq/orq.env`, permissão `0600`);
3. `orq.env` legado do plugin do Herdr (somente para chaves que não misturem `ORQ_SERVIDOR_URL`/`ORQ_TOKEN_MAQUINA` de perfis diferentes).

## Serviço `systemd --user`

No ambiente Desktop headless, rode `orq daemon` em **primeiro plano** sob `systemd --user` (sem `--detach`), preservando `daemon.lock` (instância única):

```ini
# ~/.config/systemd/user/orq-daemon.service
[Unit]
Description=orq daemon (Central de US)
After=network-online.target

[Service]
Type=simple
EnvironmentFile=-%h/.config/orq/orq.env
ExecStart=%h/.local/bin/orq daemon --espera-servidor 10m
Restart=on-failure
RestartSec=5s

[Install]
WantedBy=default.target
```

Habilite persistência após logout (`loginctl enable-linger $USER`), gere a unidade automaticamente com `orq daemon instalar-servico` e verifique com `orq doctor`.

### Receptor dedicado por instância (`orq runtime receptor`)

No `herdr-core`, envios automáticos (despacho de workers e avisos de pendência da Central web) exigem um receptor dedicado rodando sobre socket Unix exclusivo (`0600`).

#### Preparação do receptor do coordenador (antes de criar a onda)

1. Inicie o processo do coordenador encapsulado sob o receptor dedicado, no mesmo `ORQ_STATE_DIR` usado pelo `orq daemon`:

```bash
orq runtime receptor --instancia <id-exclusivo> --dir-estado "${ORQ_STATE_DIR:-$HOME/.local/state/orq}" -- <comando-do-coordenador> [args...]
```

2. Dentro da sessão do `herdr-core` (`HC_SESSION` e `HC_TERMINAL_ID` ativos, no `core_id` confirmado), registre o coordenador vinculando explicitamente o receptor **antes** de criar a onda:

```bash
orq coord registrar <nome> --runtime herdr-core --receptor <id-exclusivo>
```

3. Só depois crie a onda (`orq onda criar ...`): o `vinculo_instancia_id` fica imutável na onda.
   - **Reconectar vs novo vínculo:** se o processo do receptor original cair, lançar outro processo filho com o mesmo `--instancia` **não comprova continuidade da instância original** e não deve ser usado para tentar recuperar aviso antigo; apenas manter/reconectar o processo original garante continuidade. Registrar outro `--receptor` em `orq coord registrar` cria um novo vínculo válido apenas para **futuras ondas** e nunca desvia avisos de ondas já criadas.
   - **Sem receptor ou socket inativo:** o daemon registra `falha_pre_envio` (`ErrSemReceptor`) com causa e orientação de recuperação (sem expor caminho de socket em disco), sem simular sucesso e sem degradar para `terminal.get`+`terminal.send`.

## Atualização e reversão

Use `orq upgrade --canal release|plugin|go` (seleção explícita de canal; o `orq` não infere plugin pela presença do `herdr`).
Na troca de binário (`TrocarBinarioAtomico`), o binário anterior é preservado em `<destino>.prev` até a prova de saúde; em caso de checksum divergente ou falha de inicialização após a troca, o binário anterior é restaurado automaticamente.

## Diagnóstico (`orq doctor`)

```bash
orq doctor          # comando principal (orq plugin doctor permanece como alias compatível)
```

Verifica:
- Runtime efetivo (`herdr-core` ou `herdr`) e ausência de ambiguidade (variáveis conflitantes ou ambos presentes sem `ORQ_RUNTIME` recusam com zero efeitos);
- `hc >= 0.1.23`: `hello` (sem exigir `pid`/`uptime_ms`) e `server.status` (`core_id`, `pid`, `uptime_ms`, `keeps_running_after_logout`, `logout_linger_user`);
- `orq.env` XDG (`0600`) e serviço `systemd --user`.

## Identidade da sessão, entrega segura e recuperação

- **Identidade da sessão e prova física completa do receptor (US #180 P2):**
  - **Domínio da sessão:** `(maquina_id, runtime, canal_runtime, core_id, pane_id)` impede colisão de endereços como `t7` entre cores distintos.
  - **Associação durável tentativa ↔ receptor ↔ terminal:** antes do lançamento inicial, o despacho fixa na Central uma identidade aleatória imutável (`despacho:<id>:identidade_hc`) e consome duravelmente a única permissão inicial de lançamento (`despacho:<id>:lancamento_hc`, ambos imutáveis inclusive contra `Liberar`), além da âncora local em `$ORQ_STATE_DIR/receptores/tentativas/` sob `flock`. Labels do `hc` nunca estabelecem a associação.
  - **Prova física completa e independente:** o receptor dedicado de worker exige e comprova `VersaoProva >= 2`, `papel=worker`, `tentativa_id`, `id_inicializacao` e os 4 atributos físicos completos (`core_id`, `pane_id`, `pid` e `created_ms` do terminal observados no `hc`) tanto na sonda quanto na entrega — ausência parcial/total, divergência ou troca de processo receptor recusam com zero consumo. Coordenadores (`papel=coordenador`) recusam todo despacho, mantendo avisos e consulta de recibos.
  - **Retomada segura e histórico `finished`:** terminais `finished` de tentativas anteriores são ignorados e nunca bloqueiam o worker vivo atual; porém, uma vez consumida a permissão inicial na Central (ou com pane/sessão registrados), ausência de worker vivo ou perda do registro local retém o despacho sem relançar. Em `entrega_incerta`, a retomada consulta o recibo persistido no receptor sem reenviar.
- **Vínculo imutável na onda:** `orq coord registrar` cria uma versão imutável (`vinculo_instancia_id`); `orq onda criar` trava essa versão e todas as reservas posteriores (despacho, avisos de pendência e avisos de CI) derivam dela.
- **Entrega segura:** no `herdr-core`, envios automáticos exigem receptor dedicado por instância (canal exclusivo Unix socket), com admissão durável `pendente` antes da liberação e confirmação final apenas após evidência atribuível à instância final. Sem receptor, o envio fica bloqueado (`falha_pre_envio`/`indisponivel`) sem degradar para `terminal.get`+`terminal.send` cego.
- **Despacho headless (ressalva D4 vs CA2):** workers são lançados headless via RPC `terminal.run` (`outlive_parent: true`, `no_notify: true`, `keep: false`, `rm: false`, `env` preservando `AI_MEMORY_SESSION_ORIGIN=automation`, `AI_MEMORY_AUTO_HANDOFF=off`, `TMPDIR` e `GLAB_CONFIG_DIR`) no `core_id` confirmado do coordenador, agrupados por labels `orq.*` e abertos sob demanda no `herdr-app` sem roubar foco. Conforme decisão D4, o `orq` não manipula abas/splits visuais no `herdr-app` (divergência frente à redação literal de CA2 registrada explicitamente).
- **Limpeza segura:** restrita a terminal próprio com `keep=false` e `core_id` confirmado na mesma conexão (`terminal.kill` → aguarda `state == "finished"` → `terminal.rm`), preservando na menor dúvida.

### Conferência independente de modelo/esforço e catálogo local do `agy` (opt-in)

O parser da região ativa do pane (`internal/despacho/modelo_pane.go`) nunca executa subprocessos nem acessa a rede, nunca copia modelo ou esforço do contrato e nunca aceita correspondência por prefixo.

- **Codex (`codex-cli 0.180.0`):** extrai ID integral e esforço diretamente do rodapé ativo (`... · Context N% used · weekly M% left · GPT-6.3 Astra medium`), inclusive com linha final de atalhos (`← for agents · ? for shortcuts`) ou quebra de coluna no PTY, recusando entradas citadas/conversa, múltiplos candidatos na mesma linha ou esforço divergente/ausente.
- **`agy` (`agy 1.6.4`):** como a barra exibe apenas `<Nome> (<Esforço>)` sem o dígito de geração (ex.: `Gemini Neon (Medium)`), a resolução automática exige um artefato local gerado **explicitamente** (opt-in) contendo a própria versão do `agy` junto à saída de `agy models`:

```bash
{ agy --version; agy models; } > agy-catalogo.txt
```

Ao chamar `orq despacho executar` ou `orq despacho transicao`, passe `--catalogo-agy-arquivo agy-catalogo.txt` e `--versao-agy <versao-ativa-observada>`. O parser lê a versão do catálogo **exclusivamente** a partir do conteúdo do artefato (ex.: `agy 1.6.4`, `Antigravity CLI 1.6.4`, `versao: 1.6.4` ou `1.6.4`) e a compara com `--versao-agy`: versão ausente, ambígua (mais de uma versão no arquivo) ou divergente recusa o envio automático. Sem catálogo compatível, preserva-se a conferência manual assistida via `--modelo-observado` / `--modelo-observado-sucessor`, que continua validando família, variante e esforço contra a barra visível (recusando contradições como `Gemini Neon Pro (Medium)` contra `gemini-4-neon-medium`).

## Diagnóstico pré-ensaio de compatibilidade (`orq version` e `orq doctor`)

Antes de qualquer ensaio ou D8 assistida, confira a compatibilidade de versões entre CLI, daemon, `hc` e a Central alvo:
1. `orq version`: verifique commit, `api` e `schema` (CLI e daemon devem falar versão aceita pelo servidor alvo);
2. `hc --version`: confirme `hc >= 0.1.23`;
3. `orq doctor`: se retornar `servidor_desatualizado` (ex.: Central publicada aceitando API 17–20 enquanto a CLI fala API 21), **não** confunda com falha do adaptador `hc` — use uma Central compatível (ou ensaio isolado com `apiteste`/banco descartável) sem alterar serviços compartilhados.
4. **Confirmação atômica de despacho e ordem de atualização (US #180 R9):** a partir da API `26` (`VersaoAPIConfirmacaoAtomica`, mesma versão de introdução de `VersaoAPIDesktop`), `ConfirmarEnvioDespacho` projeta o status da US e grava a telemetria atomicamente na mesma transação SQL, e o cliente verifica explicitamente `CapacidadesDespacho` antes de qualquer reserva, spawn ou envio (impedindo falso sucesso contra servidores `v18–v25` que não anunciam a capacidade). Clientes anteriores na janela (`18–25`) preservam a semântica anterior no servidor novo. **Ordem obrigatória de atualização:** subir primeiro o `orq servidor` e depois atualizar os clientes/daemons (`orq upgrade`).

## Roteiro da demonstração assistida (D8 — pré-merge)

> **Fronteira entre ensaio isolado e D8 assistida:** os testes automatizados isolados com `hc 0.1.23` real (sessão `HC_SESSION` e XDG descartáveis, sem `herdr-app`) validam protocolo (`terminal.list`/`get`/`run` com `foreground` objeto sem vazar `argv`/`cwd`, notificações de `events.subscribe`), despacho headless, repetição idempotente, aviso web via receptor e reconciliação simulada de aviso incerto recriando o avisador (`pendencias.Servico`), mas **não provam o restart físico do processo `orq daemon`** nem **substituem** a demonstração assistida D8 no laptop (`supernova`) com `herdr-app` (fechar/reabrir janela com outra onda em foco), que continua obrigatória para liberar a PR `#94` (`orq #159`).

Após revisão independente aprovada e CI verde, executar no laptop (`herdr-app` conectado ao `hc 0.1.23` da máquina headless):
1. **Pré-voo e compatibilidade:** rodar `orq version`, `hc --version`, conferir versão do `herdr-app` e `orq doctor` (confirmando API/schema compatíveis, ausência de `servidor_desatualizado`, `core_id` efetivo e persistência após logout ativa);
2. **Coordenador com receptor dedicado + despacho headless:** iniciar o coordenador sob `orq runtime receptor --instancia <id> ...`, registrar com `orq coord registrar <nome> --runtime herdr-core --receptor <id>`, criar onda e executar `orq despacho executar` (confirmando 1 worker, 1 prompt entregue e repetição idempotente sem duplicação);
3. **Reabertura de janela com outra onda em foco (`herdr-app`):** fechar a janela do `herdr-app` durante o trabalho do worker, reabrir mantendo **outra onda em foco**, localizar o worker pelas labels `orq.*` e confirmar que o foco original não foi roubado;
4. **Entrega, revisão independente e pendência web:** concluir entrega de relatório, validar transição para revisão independente e responder uma pendência pela Central web (`POST /p/.../responder`) com TUI fechada e sem sidebar, confirmando entrega única via receptor dedicado do coordenador;
5. **Reinício do daemon com worker ativo:** reiniciar `orq daemon` durante o trabalho e confirmar reconciliação e continuidade sem duplicar processo, reserva, despacho, prompt ou aviso;
6. **Registro de evidências:** registrar SHA, versões (`orq`, API, schema, `hc`, `herdr-app`), contagens e classificação explícita por etapa (`sucesso` | `parcial` | `falha` | `nao_alcancou_etapa_alvo`) na PR/story.
