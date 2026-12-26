-- Leitores anteriores ignoram a matriz. Escritores antigos poderiam liberar envio sem prova.
-- orq:leitor-minimo 17
-- orq:escritor-minimo 33
CREATE TABLE revisao_validacao_lote (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 transicao_id bigint NOT NULL REFERENCES transicao_execucao(id),
 rodada integer NOT NULL CHECK (rodada > 0),
 chave text COLLATE "C" NOT NULL,
 autor text COLLATE "C" NOT NULL,
 conteudo text COLLATE "C" NOT NULL,
 criado_em text COLLATE "C" NOT NULL,
 UNIQUE(transicao_id, rodada, chave)
);
CREATE TABLE revisao_validacao_variante (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 lote_id bigint NOT NULL REFERENCES revisao_validacao_lote(id),
 classe_causa text COLLATE "C" NOT NULL,
 variante text COLLATE "C" NOT NULL,
 caso text COLLATE "C" NOT NULL,
 resultado text COLLATE "C" NOT NULL CHECK (resultado IN ('aprovado','falhou')),
 evidencia text COLLATE "C" NOT NULL,
 UNIQUE(lote_id,classe_causa,variante)
);
CREATE TABLE revisao_validacao_achado (
 variante_id bigint NOT NULL REFERENCES revisao_validacao_variante(id),
 achado_id bigint NOT NULL REFERENCES revisao_achado(id),
 PRIMARY KEY(variante_id,achado_id)
);
ALTER TABLE despacho_controle ADD COLUMN revisao_pr text COLLATE "C",
 ADD COLUMN revisao_versao integer;
DROP INDEX despacho_execucao_ativa_unica;
CREATE UNIQUE INDEX despacho_execucao_ativa_unica ON despacho_execucao
 (projeto,ref,ciclo,rodada,papel,(CASE WHEN papel='revisao' THEN pr_url ELSE '' END))
 WHERE estado IN ('reservado','preparando','pronto_para_envio','em_envio','entrega_incerta','enviado');
