# Notas de versão e compatibilidade de API

Política de compatibilidade do protocolo RPC (`X-Orq-Api`), matriz de suporte e procedimento de atualização gradual do `orq` (US #151).

## Distinção entre versão de protocolo, versão do binário e schema

O `orq` separa três versões independentes:

1. **Versão de protocolo da API (`api` / cabeçalho `X-Orq-Api`):** inteiro monotônico que governa o contrato HTTP/RPC entre CLI/daemon/TUI e o `orq servidor`. Só sobe quando muda assinatura, semântica ou tipo que cruza a API.
2. **Versão do binário (`versao` CalVer `AAAA.MM.DD.N` e `commit`):** identifica o build/imagem publicados. Pode mudar em qualquer deploy sem alterar a versão de protocolo. Não infira a versão instalada em uma máquina a partir do histórico Git; consulte `orq version`, `GET /api/v1/versao` ou `/maquinas` na Central.
3. **Versão do schema do banco (`schema`, `leitor_minimo`, `escritor_minimo`):** governa a compatibilidade entre o `orq servidor` e o PostgreSQL (`banco_meta`).

## Política da janela móvel de suporte

- O `orq servidor` mantém suporte à **versão atual de protocolo e a pelo menos duas versões publicadas anteriores em `main`**.
- Na transição para a **API v14**, o histórico publicado em `main` apresenta o salto `v10 -> v13` (`v11` e `v12` existiram apenas em commits intermediários do PR #78 antes do squash-merge). Por isso, o piso inicial da v14 é **v10** (faixa contínua `v10–v14`), preservando os clientes publicados em **v10** e **v13** (e as intermediárias `v11`/`v12`).
- Operações introduzidas em versões posteriores dentro da janela (por exemplo, métodos de retomada da v11, intervenção da v12 e decisão de reenvio da v13) são recusadas explicitamente com HTTP 409 `operacao_incompativel_versao` **antes de qualquer efeito** caso um cliente de versão anterior tente chamá-las, preservando todas as demais operações suportadas.
- Fora da janela:
  - Cliente abaixo do piso (`v < api_min`): HTTP 409 `cliente_desatualizado`, sem efeitos operacionais, orientando `orq upgrade`.
  - Cliente acima da versão do servidor (`v > api`): HTTP 409 `servidor_desatualizado`, sem efeitos operacionais, orientando atualizar e reiniciar o `orq servidor`.
  - `GET /api/v1/versao` permanece sempre acessível, mesmo fora da janela, informando `api`, `api_min`, `api_suportadas`, `api_publicadas`, `versao`, `commit`, `schema` e `banco`.

## Matriz de suporte publicada

| Versão do `orq servidor` | Faixa aceita (`X-Orq-Api`) | Versões publicadas cobertas (`main`) | Encerramento previsto | Limites externos recusados |
|---|---|---|---|---|
| **v14** (schema 28) | `v10–v14` | `v10` (`43dabb8d`), `v13` (`3247ab2c`), `v14` | `v15` encerra `v10` (e `v11`/`v12`); `v16` encerra `v13` | `v9` (`afd775c7`, `cliente_desatualizado`) e `v15` (`servidor_desatualizado`) |
| **v15** (schema 29) | `v13–v15` | `v13`, `v14`, `v15` (`3e3c44b6`) | `v16` encerra `v13`; `v17` encerra `v14` | `v10` (`cliente_desatualizado`) e `v16` (`servidor_desatualizado`) |
| **v16** (schema 30, #158) | `v14–v16` | `v14`, `v15` (`3e3c44b6`), `v16` (`b7c27147`) | `v17` encerra `v14`; `v18` encerra `v15` | `v13` (`cliente_desatualizado`) e `v17` (`servidor_desatualizado`) |
| **v17** (schema 30, #147) | `v15–v17` | `v15` (`3e3c44b6`), `v16` (`b7c27147`), `v17` | `v18` encerra `v15`; `v19` encerra `v16` | `v14` (`cliente_desatualizado`) e `v18` (`servidor_desatualizado`) |
| **v18** (schema 31, #148) | `v16–v18` | v16, v17, v18 | v19 encerra v16 | v15 e v19 |
| **v19** (schema 32, #149) | `v17–v19` | v17, v18, v19 | v20 encerra v17 | v16 e v20 |
| **v20** (schema 33, #167) | `v18–v20` | v18, v19, v20 | v18 mantida na v21 | v17 e v21 |
| **v21** (schema 33, #168) | `v18–v21` | v18, v19, v20, v21 | v18 mantida na v22 | v17 e v22 |
| **v22** (schema 34, #169) | `v18–v22` | v18, v19, v20, v21, v22 | v18 mantida na v23 | v17 e v23 |
| **v23** (schema 35, #170) | `v18–v23` | v18, v19, v20, v21, v22, v23 | v18 mantida na v24 | v17 e v24 |
| **v24** (schema 35, #171) | `v18–v24` | v18, v19, v20, v21, v22, v23, v24 | v18 mantida na v25 | v17 e v25 |
| **v25** (schema 36, #172) | `v18–v25` | v18, v19, v20, v21, v22, v23, v24, v25 | v26 a v32 encerram respectivamente v18 a v24 | v17 e v26 |
| **v26** (atual, schema 37, #159/#180) | `v18–v26` | v18, v19, v20, v21, v22, v23, v24, v25, v26 | v27 a v34 encerram respectivamente v18 a v25 | v17 e v27 |

A #159 e a #180 introduzem na v26 o suporte ao Herdr Desktop (`herdr-core`/`hc`), o domínio canônico de sessão, o vínculo imutável de instância (`ConsultarVinculoInstancia`), a entrega segura de avisos/CI (`ReservarAvisosCI`, `ConfirmarEntregaAvisoCI`, `AvisosIncertosParaReconciliar`, `AvisosCIIncertosParaReconciliar`) e a confirmação atômica de despacho com consulta explícita de capacidades (`CapacidadesDespacho`). A migration `0037_runtime_herdr_core.sql` mantém leitor 17 e exige escritor 37. O CI acrescenta o binário v25 de `f38d5445bff7a03838f59e1633bff546a8544098`.

A #172 exige [provas por variante](despacho-e-transicoes.md) para solicitar nova revisão de uma causa recorrente. A v25 introduz `ConsultarValidacaoVariantes`, `RegistrarValidacaoVariantes` e o alvo de revisão no vínculo manual. A migration `0036_validacao_variantes.sql` mantém leitor 17 e exige escritor 36. A vigilância preserva a URL da forja no evento e a chave original do cache. A comparação das entregas mantém portas não padrão distintas. O CI acrescenta o binário v24 de `9c75be10824ec6fc57af8751aa6fbdae50bf968b`.

A #171 acrescenta [tempos por onda](snapshot.md#tempos-automáticos-por-onda-orq-171) e distingue origem, observação e estimativa. A API v24 preserva a classificação desde v23 e aceita os clientes v18 a v23 sem os novos campos. Atualize primeiro o servidor. O schema continua em 35, com pisos 17 para leitura e 34 para escrita. O CI usa o commit `3266d4b36c77d07535658a11fbbd16b53c325a16` como binário histórico v23.

A v20 introduziu a vigilância passiva da #167. Seus três RPCs continuam disponíveis desde a v20. A v21 adiciona as leituras `ListarOndasAcompanhamento` e `ReconciliarEntregasOnda`. A rota de eventos continua disponível desde a v19. A #168 preserva o schema 33 e os pisos de leitura 17 e escrita 32.

A #169 exige leitor 17 e escritor 34. Atualize o servidor antes do daemon e da CLI. Um servidor anterior não pode retomar escritas sobre o banco migrado. Os RPCs de espera técnica exigem v22. O RPC anterior de escalada preserva análise e troca de executor e recusa modo impedido com `operacao_incompativel_versao` para evitar criar uma espera sem condição ou prazo. As cinco causas existentes de transição impedida continuam disponíveis.

A #170 acrescenta a [classificação do pré-voo](contexto-e-preflight.md) na migration `0035_classificacao_us.sql`. O registro exige API v23. As APIs v18–v22 continuam recebendo contexto e métricas sem os campos novos. O servidor com schema 34 lê e escreve sobre o schema 35 e preserva o histórico. O piso de escrita da #169 continua valendo.

Antes de integrar PRs paralelas que usem os mesmos números, conferir a ordem na main, renumerar somente migrations inéditas, recompor a restrição dos tipos de evento e rever pisos, verificações de schema, janela publicada, versão de introdução de cada método e binários históricos do CI.

> **Nota sobre builds históricos vs artefatos distribuídos:** os commits de `main` acima (`afd775c7bb87f2b369dfe1b94b13a3a1a3b91b49` = v9, `43dabb8d20a2028d8c0e58cc533fd87fe93805ad` = v10, `3247ab2c7f7aee37725d16d7cb26cc05287854cb` = v13) identificam os builds históricos validados no CI (`compat-api`). A publicação de imagens de produção (`ghcr.io/basisti/orq:production-AAAA.MM.DD.N`) depende da conclusão verde do CI sobre o `HEAD` de `main`.

## Procedimento de atualização gradual (sem interromper ondas em andamento)

Com a janela móvel ativa a partir da v14, **não é mais necessário atualizar todas as máquinas simultaneamente**:

1. **Atualizar o `orq servidor` primeiro:**
   - Publique a nova imagem do `orq servidor` e aplique o rollout.
   - As migrations aditivas (`0028_maquina_api_versao.sql`, `leitor-minimo 17`, `escritor-minimo 19`) rodam em transação única sob trava de escrita.
   - Valide `GET /api/v1/saude` e `GET /api/v1/versao` (conferindo `api`, `api_min`, `api_suportadas` e `banco`).
   - Máquinas já operando em `v10` ou `v13` continuam enviando heartbeats, recebendo avisos de pendência e operando ondas ativas sem interrupção.
2. **Acompanhar avisos antecipados na Central (`/maquinas` e `orq maquina listar`):**
   - Máquinas compatíveis em versão anterior aparecem **online** com o aviso de atualização recomendada indicando a versão do daemon e da CLI separadamente, a faixa aceita, a versão que encerrará o suporte e o comando `orq upgrade`.
   - Clientes v14+ também emitem aviso com frequência limitada no `stderr` (sem alterar `stdout` JSON nem código de saída `0`) quando o servidor avançar para v15+.
   - Máquinas que já estavam **fora da janela** (ex.: v9) aparecem como `offline · API v9 ≠ v14` com instrução para executar `orq upgrade` imediatamente.
3. **Atualizar máquina por máquina antes do fim do suporte:**
   - Em cada máquina, rode `orq upgrade` na janela mais conveniente (antes de o servidor avançar para a versão que encerra o suporte dela).
   - Reabra eventuais panes `orq tui` listados em `tuis_para_reabrir`.

## Ordem de reversão (rollback)

Caso seja necessário reverter o `orq servidor` de v14 para v13 (ou v10):

1. Como a migration `0028_maquina_api_versao.sql` mantém `leitor-minimo 17` e `escritor-minimo 19`, o banco migrado permanece legível e gravável por servidores v13/v10 sem desfazer a migration.
2. **Atenção ao protocolo após rollback:** servidores anteriores à v14 (como v13 e v10) exigem **igualdade exata** de `X-Orq-Api`. Portanto, após reverter o servidor, alinhe **todas** as máquinas cujos clientes falem versão divergente da versão de destino antes de retomar:
   - **Rollback do servidor para v13:** máquinas em `v14` (recusadas com `servidor_desatualizado`) e máquinas mantidas em `v10` pela janela (recusadas com `cliente_desatualizado`) devem rodar `orq upgrade --ref 3247ab2c7f7aee37725d16d7cb26cc05287854cb`.
   - **Rollback do servidor para v10:** máquinas em `v14` ou `v13` (recusadas com `servidor_desatualizado`) devem rodar `orq upgrade --ref 43dabb8d20a2028d8c0e58cc533fd87fe93805ad`.
3. Consulte o roteiro completo de operação e rollback em [atualizacao-coordenada.md](atualizacao-coordenada.md).
