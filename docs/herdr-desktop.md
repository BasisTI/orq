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

No `herdr-core`, envios automáticos exigem um receptor dedicado rodando sobre socket Unix exclusivo (`0600`):

```bash
orq runtime receptor --instancia <id> [--vinculo <vinculo_instancia_id>] -- <comando-do-agente> [args...]
```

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

- **Domínio da sessão:** `(maquina_id, runtime, canal_runtime, core_id, pane_id)` impede colisão de endereços como `t7` entre cores distintos.
- **Vínculo imutável na onda:** `orq coord registrar` cria uma versão imutável (`vinculo_instancia_id`); `orq onda criar` trava essa versão e todas as reservas posteriores (despacho, avisos de pendência e avisos de CI) derivam dela.
- **Entrega segura:** no `herdr-core`, envios automáticos exigem receptor dedicado por instância (canal exclusivo Unix socket), com admissão durável `pendente` antes da liberação e confirmação final apenas após evidência atribuível à instância final. Sem receptor, o envio fica bloqueado (`falha_pre_envio`/`indisponivel`) sem degradar para `terminal.get`+`terminal.send` cego.
- **Despacho headless (ressalva D4 vs CA2):** workers são lançados headless via RPC `terminal.run` (`outlive_parent: true`, `no_notify: true`, `keep: false`, `rm: false`, `env` preservando `AI_MEMORY_SESSION_ORIGIN=automation`, `AI_MEMORY_AUTO_HANDOFF=off`, `TMPDIR` e `GLAB_CONFIG_DIR`) no `core_id` confirmado do coordenador, agrupados por labels `orq.*` e abertos sob demanda no `herdr-app` sem roubar foco. Conforme decisão D4, o `orq` não manipula abas/splits visuais no `herdr-app` (divergência frente à redação literal de CA2 registrada explicitamente).
- **Limpeza segura:** restrita a terminal próprio com `keep=false` e `core_id` confirmado na mesma conexão (`terminal.kill` → aguarda `state == "finished"` → `terminal.rm`), preservando na menor dúvida.

## Roteiro da demonstração assistida (D8 — pré-merge)

Após revisão independente aprovada e CI verde, executar no laptop (`herdr-app` conectado ao `hc 0.1.23` da máquina headless):
1. Rodar `orq doctor` e registrar `orq version`, `hc --version`, versão do `herdr-app` e `core_id` efetivo;
2. Registrar coordenador no `herdr-core` (`orq coord registrar <nome> --runtime herdr-core`), criar onda e despachar worker headless;
3. Fechar a janela do `herdr-app` durante o despacho, reabrir com outra onda em foco e localizar o worker pelas labels `orq.*` sem roubar foco;
4. Concluir entrega de relatório, validar transição para revisão independente e responder uma pendência pela Central web com TUI fechada e sem sidebar;
5. Reiniciar `orq daemon` e confirmar reconciliação sem duplicação nem perda de estado, registrando SHA, versões, contagens e classificação (`sucesso` | `falha` | `nao_alcancou_etapa_alvo`) na PR/story.
