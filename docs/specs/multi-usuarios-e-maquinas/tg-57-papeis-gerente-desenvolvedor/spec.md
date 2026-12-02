# TG-57 — Criar os papéis de Gerente e Desenvolvedor

**Épico:** [Operar o orq com vários usuários e várias máquinas](../README.md)
**Depende de:** TG-56 (usuário autenticado)
**Status da spec:** em validação (rodada r1)

## O que muda

A Central passa a ter dono por onda e dois papéis (D1, D2, D3):

- **Desenvolvedor:** vê e opera só as ondas que ele mesmo criou.
- **Gerente:** vê as ondas e pendências de todos. Nas ondas dos outros, só se comunica: responde pendências e envia mensagens ao coordenador. Não cria, não adiciona US, não muda status, não encerra. As próprias ondas ele opera como um Desenvolvedor.

O papel vem do Keycloak: quem tem o *client role* `orq-gerente` no client do `orq` é Gerente; quem não tem é Desenvolvedor. O `orq` não guarda nem edita papéis.

## Dono da onda

Toda onda tem um dono: o usuário que a criou (`orq onda criar`). As US, pendências, mensagens, specs e links públicos da onda seguem o dono dela. Na importação do `central.db` atual, o dono é o usuário dado por flag (o responsável).

## Matriz

| Ação | Desenvolvedor, própria onda | Desenvolvedor, onda alheia | Gerente, própria onda | Gerente, onda alheia |
|---|---|---|---|---|
| Ver onda, US, pendências, spec | sim | não (404) | sim | sim |
| Responder pendência | sim | não (404) | sim | sim |
| Enviar mensagem ao coordenador | sim | não (404) | sim | sim |
| Criar, adicionar US, mudar status, encerrar | sim | não (404) | sim | não (403) |
| Registrar spec, resolver pendência | sim | não (404) | sim | não (403) |

404 para o Desenvolvedor, e não 403, para não revelar que a onda existe. O 403 do Gerente traz um código de erro próprio.

## Web

- Selo de usuário na onda, ao lado do selo de máquina (TG-58).
- Filtro por usuário em Todos e Pendências, guardado no endereço como os filtros de hoje (combinação impossível normalizada); só o Gerente vê o filtro.
- O `respondida_por` e o autor da mensagem mostram quem foi, o que diferencia a resposta do Gerente da do dono.

## Critérios de aceite

1. Quem tem o *client role* `orq-gerente` no token é Gerente; quem não tem é Desenvolvedor. A troca de papel no Keycloak vale a partir do próximo login ou da próxima renovação do token, sem nada a fazer no `orq`.
2. Toda onda tem um dono: o usuário que a criou. Na importação, esse dono é o responsável.
3. O Desenvolvedor só vê as próprias ondas e pendências, na web, na API, no `orq snapshot`, na TUI e na página da onda. Acessar uma onda alheia pelo endereço dá 404, e não 403, para não revelar que ela existe.
4. O Gerente vê as ondas e pendências de todos. Responde pendências e envia mensagens em qualquer onda, e o `respondida_por` e o autor da mensagem registram quem foi.
5. Nas ondas alheias, o Gerente recebe 403 com um código de erro próprio ao criar, adicionar US, mudar status, encerrar, registrar spec ou resolver pendência.
6. A web mostra o selo de usuário na onda e o filtro por usuário em Todos e Pendências, com o filtro guardado no endereço. O Desenvolvedor não vê o filtro.
7. O snapshot ganha o dono da onda. Se mudar o sentido de algum campo, a `versao` sobe e o `docs/snapshot.md` é atualizado.

## Decisões

[decisoes.md](decisoes.md).
