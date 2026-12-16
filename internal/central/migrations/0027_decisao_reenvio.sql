-- orq:leitor-minimo 17
-- orq:escritor-minimo 19
-- A main não opera as tabelas de retomada dos Drafts. A coluna é opcional
-- para todas as demais pendências. Nenhum texto legado concede autorização.
ALTER TABLE pendencia ADD COLUMN tentativa_reenvio_id BIGINT REFERENCES retomada_tentativa(id);
CREATE UNIQUE INDEX pendencia_reenvio_aberta ON pendencia(tentativa_reenvio_id)
  WHERE aberta AND tentativa_reenvio_id IS NOT NULL;

-- Os Drafts já guardavam a rota de ParseMR sem query, fragmento ou subpágina.
-- Unificar protocolo, porta padrão, ponto terminal e caixa antes de classificar
-- versões. Conservar a grafia original para auditoria das linhas reunidas.
CREATE TEMP TABLE pr_migracao ON COMMIT DROP AS
SELECT pr_url AS original,
       regexp_replace(lower(pr_url), '^https?://([^/]+?)[.]?(:0*(80|443))?/', 'https://\1/') AS canonica
FROM (
 SELECT pr_url FROM entrega_rodada UNION SELECT pr_url FROM retomada_tentativa
 UNION SELECT pr_url FROM revisao_achado UNION SELECT pr_url FROM revisao_pr_aprovacao
 UNION SELECT pr_url FROM revisao_pr_aprovacao_hist UNION SELECT pr_url FROM revisao_classe_decisao
) p WHERE pr_url IS NOT NULL AND pr_url <> '';

-- Guardar as linhas originais nos casos de colisão de chave única.
CREATE TABLE revisao_pr_legado (
 origem TEXT COLLATE "C" NOT NULL, registro JSONB NOT NULL
);
WITH ordem AS (
 SELECT id, row_number() OVER (PARTITION BY projeto,ref,ciclo,rodada,canonica,sha,versao ORDER BY id) AS pos
 FROM entrega_rodada JOIN pr_migracao ON pr_url=original
), repetidas AS (
 DELETE FROM entrega_rodada e USING ordem o WHERE e.id=o.id AND o.pos>1 RETURNING e.*
)
INSERT INTO revisao_pr_legado SELECT 'entrega_rodada',to_jsonb(r) FROM repetidas r;

WITH ordem AS (
 SELECT id, row_number() OVER (PARTITION BY projeto,ref,ciclo,rodada,canonica,classe_causa,variante ORDER BY id) AS pos
 FROM revisao_achado JOIN pr_migracao ON pr_url=original
), repetidas AS (
 DELETE FROM revisao_achado a USING ordem o WHERE a.id=o.id AND o.pos>1 RETURNING a.*
)
INSERT INTO revisao_pr_legado SELECT 'revisao_achado',to_jsonb(r) FROM repetidas r;

-- O histórico de aprovações é integral. Só a projeção vigente é reduzida.
WITH ordem AS (
 SELECT id, row_number() OVER (PARTITION BY projeto,ref,ciclo,canonica ORDER BY rodada DESC,versao DESC,id DESC) AS pos
 FROM revisao_pr_aprovacao JOIN pr_migracao ON pr_url=original
)
DELETE FROM revisao_pr_aprovacao a USING ordem o WHERE a.id=o.id AND o.pos>1;

UPDATE entrega_rodada SET pr_url=canonica FROM pr_migracao WHERE pr_url=original AND original<>canonica;
UPDATE retomada_tentativa SET pr_url=canonica FROM pr_migracao WHERE pr_url=original AND original<>canonica;
UPDATE revisao_achado SET pr_url=canonica FROM pr_migracao WHERE pr_url=original AND original<>canonica;
UPDATE revisao_pr_aprovacao_hist SET pr_url=canonica FROM pr_migracao WHERE pr_url=original AND original<>canonica;
UPDATE revisao_pr_aprovacao SET pr_url=canonica FROM pr_migracao WHERE pr_url=original AND original<>canonica;
DELETE FROM revisao_pr_aprovacao p USING revisao_achado a
 WHERE (p.projeto,p.ref,p.ciclo,p.pr_url)=(a.projeto,a.ref,a.ciclo,a.pr_url) AND a.rodada>p.rodada;

-- Preservar códigos e vínculos. Episódios abertos têm prioridade sobre
-- resolvidos. Conservar também os originais se duas grafias abriram o mesmo episódio.
WITH ordem AS (
 SELECT id, row_number() OVER (PARTITION BY projeto,ref,ciclo,canonica,classe_causa ORDER BY escalada_rodada DESC,id DESC) AS pos
 FROM revisao_classe_decisao JOIN pr_migracao ON pr_url=original WHERE status='aberta'
), repetidas AS (
 DELETE FROM revisao_classe_decisao d USING ordem o WHERE d.id=o.id AND o.pos>1 RETURNING d.*
)
INSERT INTO revisao_pr_legado SELECT 'revisao_classe_decisao',to_jsonb(r) FROM repetidas r;
CREATE TEMP TABLE episodios_migracao ON COMMIT DROP AS
SELECT id,canonica,row_number() OVER (PARTITION BY projeto,ref,ciclo,canonica,classe_causa ORDER BY (status='aberta'),escalada_rodada,id) AS seq
 FROM revisao_classe_decisao JOIN pr_migracao ON pr_url=original;
UPDATE revisao_classe_decisao SET pr_url='migracao-' || id;
UPDATE revisao_classe_decisao d SET pr_url=e.canonica,sequencia=e.seq FROM episodios_migracao e WHERE d.id=e.id;
