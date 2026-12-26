-- orq:leitor-minimo 17
-- orq:escritor-minimo 34
-- Escritores antigos ignoram o veto antes de reservar e enviar.
ALTER TABLE acompanhamento_evento DROP CONSTRAINT acompanhamento_evento_tipo_check,
 ADD CONSTRAINT acompanhamento_evento_tipo_check CHECK (tipo IN (
    'relatorio_entregue',
    'relatorio_invalido',
    'fim_background',
    'worker_parado',
    'worker_bloqueado',
    'pane_sumido',
    'pendencia_respondida',
    'reserva_proxima_vencer',
    'reserva_vencida',
    'sha_alterado',
    'ci_resultado',
    'pr_mesclada',
    'pr_fechada',
    'pr_reaberta',
    'dependencia_satisfeita',
    'fonte_indisponivel',
    'fonte_recuperada',
    'estado_desconhecido',
    'espera_tecnica_incompleta', 'espera_tecnica_vencida'
 ));

CREATE TABLE espera_tecnica (
 id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 onda_id BIGINT NOT NULL REFERENCES onda(id),
 projeto TEXT COLLATE "C" NOT NULL,
 ref BIGINT NOT NULL,
 ciclo BIGINT NOT NULL,
 origem TEXT COLLATE "C" NOT NULL,
 origem_id BIGINT NOT NULL DEFAULT 0,
 rodada BIGINT NOT NULL DEFAULT 0,
 pr_url TEXT COLLATE "C" NOT NULL DEFAULT '',
 classe TEXT COLLATE "C" NOT NULL DEFAULT '',
 motivo TEXT COLLATE "C" NOT NULL DEFAULT '',
 responsavel TEXT COLLATE "C" NOT NULL DEFAULT '',
 proxima_acao TEXT COLLATE "C" NOT NULL DEFAULT '',
 condicao TEXT COLLATE "C" NOT NULL DEFAULT '',
 reavaliar_em TIMESTAMPTZ,
 autor TEXT COLLATE "C" NOT NULL,
 aberta_em TEXT COLLATE "C" NOT NULL,
 atualizada_em TEXT COLLATE "C" NOT NULL,
 encerrada_em TEXT COLLATE "C",
 evidencia TEXT COLLATE "C" NOT NULL DEFAULT '',
 revisao BIGINT NOT NULL DEFAULT 1,
 geracao BIGINT NOT NULL DEFAULT 1,
 legado BOOLEAN NOT NULL DEFAULT false,
 escalada_em TEXT COLLATE "C",
 CHECK (legado OR (btrim(motivo) <> '' AND btrim(responsavel) <> '' AND
  btrim(proxima_acao) <> '' AND (btrim(condicao) <> '' OR reavaliar_em IS NOT NULL)))
);
CREATE UNIQUE INDEX espera_vigente ON espera_tecnica(onda_id,projeto,ref,ciclo,origem,origem_id)
 WHERE encerrada_em IS NULL;
CREATE INDEX espera_prazo ON espera_tecnica(onda_id,reavaliar_em,id)
 WHERE encerrada_em IS NULL AND escalada_em IS NULL;

-- Conservar a origem e os valores disponíveis, sem atribuir prazos retroativos.
INSERT INTO espera_tecnica(onda_id,projeto,ref,ciclo,origem,origem_id,rodada,pr_url,classe,
 motivo,responsavel,proxima_acao,autor,aberta_em,atualizada_em,legado)
 SELECT d.onda_id,d.projeto,d.ref,d.ciclo,'revisao_classe_decisao',d.id,
 COALESCE(d.rodada_escalada_tecnica,d.escalada_rodada,d.primeira_rodada),d.pr_url,d.classe_causa,
 COALESCE(d.impedimento,''),COALESCE(d.responsavel,''),COALESCE(d.proxima_acao,''),
 'migração',d.atualizada_em,d.atualizada_em,true
 FROM revisao_classe_decisao d JOIN us u USING(onda_id,projeto,ref,ciclo)
 JOIN onda o ON o.id=d.onda_id
 WHERE o.encerrada_em IS NULL AND u.status <> 'done' AND d.status='aberta' AND d.natureza='tecnica' AND d.estagio='impedido';

INSERT INTO espera_tecnica(onda_id,projeto,ref,ciclo,origem,origem_id,rodada,pr_url,
 motivo,autor,aberta_em,atualizada_em,legado)
 SELECT t.onda_id,t.projeto,t.ref,t.ciclo,'transicao_execucao',t.id,t.rodada,COALESCE(t.pr_url,''),
 COALESCE(t.motivo,''),'migração',t.atualizado_em,t.atualizado_em,true
 FROM transicao_execucao t JOIN us u USING(onda_id,projeto,ref,ciclo)
 JOIN onda o ON o.id=t.onda_id
 WHERE o.encerrada_em IS NULL AND u.status <> 'done' AND t.estado='impedida'
 AND (t.motivo IS DISTINCT FROM 'impedimento_tecnico_pos_escalada' OR NOT EXISTS (
 SELECT 1 FROM revisao_classe_decisao d WHERE (d.onda_id,d.projeto,d.ref,d.ciclo)
 = (t.onda_id,t.projeto,t.ref,t.ciclo) AND lower(d.pr_url)=lower(t.pr_url)
 AND d.natureza='tecnica' AND d.estagio IN ('impedido','resolvido')));

-- Encerrar a espera administrativa não autoriza repetir uma solução da #158.
CREATE VIEW veto_tecnico AS
 SELECT onda_id,projeto,ref,ciclo FROM espera_tecnica WHERE encerrada_em IS NULL
 UNION ALL
 SELECT onda_id,projeto,ref,ciclo FROM revisao_classe_decisao
 WHERE natureza='tecnica' AND status='aberta' AND estagio='impedido';

CREATE TABLE operacao_espera (
 onda_id BIGINT NOT NULL, projeto TEXT COLLATE "C" NOT NULL, ref BIGINT NOT NULL, ciclo BIGINT NOT NULL,
 chave TEXT COLLATE "C" NOT NULL, pedido TEXT COLLATE "C" NOT NULL, resultado TEXT COLLATE "C" NOT NULL,
 PRIMARY KEY(onda_id,projeto,ref,ciclo,chave)
);
