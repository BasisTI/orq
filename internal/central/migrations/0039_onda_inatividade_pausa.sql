-- Pausa explícita de onda e detecção autoritativa de inatividade (US #194).
-- Migration estritamente aditiva: leitores de schema 17+ e escritores de schema 37+ seguem compatíveis.
--
-- orq:leitor-minimo 17
-- orq:escritor-minimo 37

ALTER TABLE onda ADD COLUMN pausada_em TEXT COLLATE "C";
ALTER TABLE onda ADD COLUMN pausa_motivo TEXT COLLATE "C";
ALTER TABLE onda ADD COLUMN pausada_por TEXT COLLATE "C";
ALTER TABLE onda ADD COLUMN ultima_atividade_em TEXT COLLATE "C";
ALTER TABLE onda ADD COLUMN atividade_passiva_ate TEXT COLLATE "C";

UPDATE onda o
SET ultima_atividade_em = COALESCE(
  (SELECT MAX(e.ts) FROM evento e
   WHERE e.onda_id = o.id
     AND e.tipo IN (
       'onda.criar', 'onda.adicionar', 'onda.retomar',
       'us.status', 'us.revisao', 'us.espera', 'us.espera_tecnica', 'us.classificacao',
       'us.pr_aprovada', 'us.achado', 'us.classe_escalada', 'us.classe_decisao',
       'us.classe_redesenho', 'us.classe_escalada_tecnica', 'us.classe_impedimento',
       'us.retomada_solicitada', 'us.retomada_em_envio', 'us.retomada_atualizada', 'us.retomada_impedida',
       'mr.add', 'mr.rm', 'mr.precondicao', 'mr.estado', 'spec.registrar',
       'pend.add', 'pend.responder', 'pend.resolver', 'pend.itens_responder',
       'msg.enviar', 'msg.responder',
       'despacho.iniciado', 'despacho.etapa', 'despacho.envio_reivindicado',
       'despacho.enviado', 'despacho.reconciliado', 'despacho.entrega_incerta', 'despacho.falha_parcial',
       'transicao.iniciada', 'transicao.concluida', 'transicao.bloqueada',
       'worker.abrir', 'worker.enviar', 'worker.fechar'
     )),
  o.criada_em
)
WHERE o.ultima_atividade_em IS NULL;

CREATE TABLE onda_inatividade (
  onda_id            BIGINT PRIMARY KEY REFERENCES onda(id) ON DELETE CASCADE,
  ciclo_atividade_em TEXT COLLATE "C" NOT NULL,
  patamar_indice     INT NOT NULL DEFAULT 0,
  patamar_rotulo     TEXT COLLATE "C" NOT NULL DEFAULT '',
  alerta_em          TEXT COLLATE "C" NOT NULL DEFAULT '',
  resolvida_em       TEXT COLLATE "C",
  aviso_coord_estado TEXT COLLATE "C" NOT NULL DEFAULT 'nao_aplicavel'
    CHECK (aviso_coord_estado IN ('nao_aplicavel', 'pendente', 'enviado', 'falhou')),
  aviso_coord_em     TEXT COLLATE "C",
  aviso_coord_erro   TEXT COLLATE "C",
  aviso_coord_chave  TEXT COLLATE "C" NOT NULL DEFAULT '',
  atualizada_em      TEXT COLLATE "C" NOT NULL
);

CREATE INDEX onda_inatividade_aviso_pendente
  ON onda_inatividade (aviso_coord_estado, onda_id)
  WHERE resolvida_em IS NULL AND aviso_coord_estado = 'pendente';
