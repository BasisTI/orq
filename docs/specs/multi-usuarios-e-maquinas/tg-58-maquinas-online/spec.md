# TG-58 — Mostrar máquinas online e onde cada onda executa

**Épico:** [Operar o orq com vários usuários e várias máquinas](../README.md)
**Depende de:** TG-56 (token por máquina) e TG-57 (dono e visibilidade); usa o canal de ações da US nova "CLI e daemon falando com o servidor"
**Status da spec:** em validação (rodada r1)

## O que muda

Um usuário trabalha em mais de uma máquina (estação de trabalho e servidor sempre ligado). A Central mostra quais estão online e em qual máquina cada onda executa (D1, D2, D3).

## Máquina

- O daemon **registra a máquina** na primeira autenticação (login ou token de máquina), com o nome vindo do `hostname`. O dono renomeia pela CLI (`orq maquina renomear <nome>`) ou pela web. Duas máquinas do mesmo usuário não podem ter o mesmo nome.
- **Online:** o daemon envia *heartbeat* a cada 15 s; a máquina está online enquanto o último *heartbeat* tem menos de 1 min, e offline depois. Os dois tempos são configuráveis no servidor.
- **Estado de máquina offline:** o que veio dela (agentes e panes do Herdr, MRs, Taiga e specs das ondas dela) aparece `vencido`, nunca como atual.
- **Ações pendentes:** ação destinada a uma máquina offline (aviso ao coordenador, limpeza, nome do pane) fica guardada no servidor e é entregue, sem duplicar, quando o daemon dela volta.
- **Revogação:** revogar o token da máquina (TG-56) a deixa offline e encerra a conexão do daemon.

## Onda

A onda **executa na máquina do coordenador que a criou**, registrada no `orq onda criar`.

## Web

- **Selo de máquina na onda**, com online ou offline.
- **Lista de máquinas no cabeçalho**, compacta, com o estado de cada uma. O Gerente vê as de todos, agrupadas por usuário.
- As abas não mudam.
- O nome da máquina e o do usuário podem aparecer na web; nome de pane e workspace do Herdr continuam fora da web e do diário.

## Critérios de aceite

1. Na primeira autenticação, o daemon registra a máquina com o nome vindo do `hostname`. O dono renomeia a máquina pela CLI (`orq maquina renomear`) ou pela web. Duas máquinas do mesmo usuário não podem ter o mesmo nome.
2. O daemon envia *heartbeat* a cada 15 s. A máquina aparece online enquanto o último *heartbeat* tem menos de 1 min, e offline depois disso. Os dois tempos podem ser configurados no servidor.
3. O estado que veio de uma máquina offline (agentes, panes, MRs e Taiga das ondas dela) aparece como `vencido`, nunca como atual.
4. A onda guarda a máquina em que foi criada, e a web mostra na onda o selo da máquina, com online ou offline.
5. O cabeçalho mostra a lista compacta das máquinas do usuário, com o estado de cada uma. O Gerente vê as máquinas de todos, agrupadas por usuário.
6. Ação destinada a uma máquina offline (aviso, limpeza, nome do pane) fica guardada e é entregue quando o daemon dela volta, sem duplicar.
7. Revogar o token de uma máquina (TG-56) a deixa offline e encerra a conexão do daemon dela.
8. O nome da máquina e o do usuário podem aparecer na web. Nome de pane e workspace do Herdr continuam fora da web e do diário.

## Decisões

[decisoes.md](decisoes.md).
