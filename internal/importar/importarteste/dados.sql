-- Um central.db de schema 13 com pelo menos uma linha em cada tabela, como o orq anterior a deixaria.
INSERT INTO banco_meta (chave, valor) VALUES ('leitor_minimo', '4'), ('escritor_minimo', '13');

INSERT INTO coordenador (nome, pane_id, workspace_id, projeto_padrao, registrado_em) VALUES
  ('assistente', 'wA:p1', 'wA', 'orq', '2026-10-01T10:00:00Z'),
  ('outro', NULL, NULL, 'colaboradados', '2026-10-02T10:00:00Z');

INSERT INTO onda (id, coordenador, titulo, nome, autorizacao_ate, ordem, criada_em, encerrada_em) VALUES
  (3, 'outro', 'Onda antiga', NULL, 'plano', 'livre', '2026-10-02T11:00:00Z', '2026-10-03T11:00:00Z'),
  (7, 'assistente', 'Central multiusuário', 'multi', 'merge', 'estrita', '2026-11-01T11:00:00Z', NULL);

INSERT INTO us (projeto, ref, onda_id, posicao, status, pane_id, papel, rodada, modelo, esforco, espera_motivo, proxima_pendencia, atualizado_em) VALUES
  ('colaboradados', 5, 3, 1, 'done', NULL, NULL, NULL, NULL, NULL, NULL, 1, '2026-10-03T10:00:00Z'),
  ('orq', 1, 7, 1, 'done', NULL, NULL, NULL, NULL, NULL, NULL, 1, '2026-11-02T10:00:00Z'),
  ('orq', 2, 7, 2, 'exec', 'wA:p9', 'implementacao', 1, 'claude-sonnet-5-5', 'medium', 'aguardando a MR', 4, '2026-11-03T10:00:00Z'),
  ('orq', 3, 7, 3, 'wait', NULL, NULL, NULL, NULL, NULL, NULL, 1, '2026-11-01T11:00:00Z');

INSERT INTO dependencia (projeto, ref, dep_projeto, dep_ref) VALUES ('orq', 3, 'orq', 2);

INSERT INTO mr (id, projeto, ref, url, projeto_path, iid, iac, estado, precondicao, adicionada_em) VALUES
  (4, 'orq', 1, 'https://github.com/BasisTI/orq/pull/1', 'BasisTI/orq', 1, 0, 'mesclada', NULL, '2026-11-01T12:00:00Z'),
  (9, 'orq', 2, 'https://gitlab.basis.com.br/basis/iac/argocd-apps/-/merge_requests/2', 'basis/iac/argocd-apps', 2, 1, 'draft', 'a imagem publicada', '2026-11-03T12:00:00Z');

INSERT INTO pendencia (id, projeto, ref, numero, tipo, texto, pane_origem, aberta, resposta, aberta_em, resolvida_em, detalhe, opcoes, slug, arquivo, arquivo_hash,
    arquivo_alterado, autor, resposta_opcao, respondida_em, respondida_por, avisada_em, abertura_avisada_em, aviso_falhou_em, resposta_versao, sha_validacao) VALUES
  (5, 'orq', 2, 1, 'decisao', 'Qual registry usar?', 'wA:p9', 1, NULL, '2026-11-03T13:00:00Z', NULL, '## Contexto
Um registro.', '[{"id":1,"titulo":"GHCR","descricao":"publico","recomendada":true},{"id":2,"titulo":"Nexus","descricao":"interno"}]', 'registry', '/home/x/registry.md', 'abc', NULL, 'executor', NULL, NULL, NULL, NULL, '2026-11-03T13:01:00Z', NULL, 0, NULL),
  (6, 'orq', 2, 2, 'duvida', 'Pode apagar o legado?', NULL, 0, 'pode', '2026-11-02T13:00:00Z', '2026-11-02T15:00:00Z', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, '2026-11-02T14:00:00Z', 'cedric', '2026-11-02T14:01:00Z', NULL, NULL, 2, NULL),
  (8, 'orq', 2, 3, 'validacao', 'Spec da TG-2 pronta para validar', NULL, 0, 'ok', '2026-11-02T16:00:00Z', '2026-11-02T17:00:00Z', NULL, '[{"id":1,"titulo":"Aprovar"},{"id":2,"titulo":"Pedir ajustes"}]', 'validar', NULL, NULL, NULL, 'executor', 1, '2026-11-02T16:30:00Z', 'cedric', '2026-11-02T16:31:00Z', '2026-11-02T16:01:00Z', NULL, 1, 'aaaa000000000000000000000000000000000000');

INSERT INTO evento (id, ts, coordenador, onda_id, projeto, ref, tipo, detalhe) VALUES
  (1, '2026-10-01T10:00:00Z', 'assistente', NULL, NULL, NULL, 'coord.registrar', '{"pane_id":"wA:p1"}'),
  (2, '2026-11-01T11:00:00Z', 'assistente', 7, NULL, NULL, 'onda.criar', '{"titulo":"Central multiusuário"}'),
  (3, '2026-11-02T14:00:00Z', 'assistente', 7, 'orq', 2, 'pend.responder', '{"id":"TG-2#P2","texto":"pode","por":"cedric"}'),
  (4, '2026-11-02T15:00:00Z', 'assistente', 7, 'orq', 2, 'pend.responder', '{"id":"TG-2#P2","texto":"pode","por":"cedric"}'),
  (5, '2026-11-02T16:00:00Z', 'assistente', 7, 'orq', 2, 'spec.registrar', '{"caminho":"docs/specs/x/tg-2-spec","mr_url":"https://github.com/BasisTI/orq/pull/20"}');

INSERT INTO mensagem (id, onda_id, texto, enviada_por, enviada_em, avisada_em, aviso_falhou_em, resposta, respondida_por, respondida_em) VALUES
  (2, 7, 'Como vai?', 'cedric', '2026-11-03T09:00:00Z', '2026-11-03T09:00:05Z', NULL, 'Bem.', 'assistente', '2026-11-03T09:10:00Z');

INSERT INTO spec (projeto, ref, caminho, mr_url, registrada_em, atualizada_em, versao) VALUES
  ('orq', 2, 'docs/specs/x/tg-2-spec', 'https://github.com/BasisTI/orq/pull/20', '2026-11-02T16:00:00Z', '2026-11-02T16:00:00Z', 1);
INSERT INTO spec_versao (projeto, ref, sha, lida_em, caminho, mr_url) VALUES
  ('orq', 2, 'aaaa000000000000000000000000000000000000', '2026-11-02T16:05:00Z', 'docs/specs/x/tg-2-spec', 'https://github.com/BasisTI/orq/pull/20');
INSERT INTO spec_arquivo (projeto, ref, sha, caminho, papel, ordem, conteudo, tamanho, grande_demais) VALUES
  ('orq', 2, 'aaaa000000000000000000000000000000000000', 'docs/specs/x/tg-2-spec/spec.md', 'pasta', 0, '# Spec importada

Texto da spec importada.', 40, 0),
  ('orq', 2, 'aaaa000000000000000000000000000000000000', 'docs/specs/x/tg-2-spec/grande.md', 'pasta', 1, '', 2000000, 1);
INSERT INTO spec_leitura (projeto, ref, sha, consultado_em) VALUES ('orq', 2, 'aaaa000000000000000000000000000000000000', '2026-11-02T16:05:00Z');
INSERT INTO spec_conferencia (projeto, ref, valor, valor_em, consultado_em) VALUES ('orq', 2, '{"sha_aprovado":"aaaa000000000000000000000000000000000000","sha_cabeca":"aaaa000000000000000000000000000000000000","pode_mesclar":true,"mudou_na_pasta":[],"fora_da_pasta":[]}', '2026-11-02T17:00:00Z', '2026-11-02T17:00:00Z');

-- O código do link ativo é 'LINK-ATIVO-0000000000000000000000000000000' (43 caracteres).
INSERT INTO spec_link (id, projeto, ref, hash, rotulo, criado_em, expira_em, revogado_em, ultimo_acesso, acessos) VALUES
  (3, 'orq', 2, 'HASH_ATIVO', 'cliente X', '2026-11-02T18:00:00Z', NULL, NULL, '2026-11-02T19:00:00Z', 4),
  (4, 'orq', 2, 'HASH_REVOGADO', 'cliente Y', '2026-11-02T18:00:00Z', NULL, '2026-11-02T18:30:00Z', NULL, 0);

INSERT INTO cache (fonte, chave, valor, valor_em, consultado_em) VALUES
  ('taiga', 'orq/2', '{"titulo":"Importar o central.db","status":"In progress"}', '2026-11-03T10:00:00Z', '2026-11-03T10:00:00Z'),
  ('herdr', '', '{"panes":{},"workspaces":{}}', '2026-11-03T10:00:00Z', '2026-11-03T10:00:00Z');
INSERT INTO suspensao (ferramenta, codigo, mensagem, desde) VALUES ('glab', 'auth', 'expirou', '2026-11-03T10:00:00Z');
INSERT INTO token_publicado (alvo, alvo_id, nome, valor, publicado_em) VALUES ('pane', 'wA:p1', 'orq', '1 Exec', '2026-11-03T10:00:00Z');
