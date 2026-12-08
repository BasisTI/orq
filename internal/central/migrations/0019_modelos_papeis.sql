-- Modelo e esforço por papel (US #128): coordenador (na tabela coordenador e na onda), executor
-- (implementacao) e revisor (revisao) na US, sem sobrescrever o modelo do executor quando a US
-- entra em revisão. Só acrescenta colunas nulas e preenche os novos campos de US a partir do
-- modelo legado já gravado: leitores de schema 17 ou 18 seguem lendo, mas escritores anteriores
-- não conhecem as colunas por papel e deixariam o estado divergente, então exige escritor 19.
--
-- orq:leitor-minimo 17
-- orq:escritor-minimo 19

ALTER TABLE coordenador ADD COLUMN modelo TEXT COLLATE "C";
ALTER TABLE coordenador ADD COLUMN esforco TEXT COLLATE "C";

ALTER TABLE onda ADD COLUMN modelo TEXT COLLATE "C";
ALTER TABLE onda ADD COLUMN esforco TEXT COLLATE "C";

ALTER TABLE us ADD COLUMN modelo_executor TEXT COLLATE "C";
ALTER TABLE us ADD COLUMN esforco_executor TEXT COLLATE "C";
ALTER TABLE us ADD COLUMN modelo_revisor TEXT COLLATE "C";
ALTER TABLE us ADD COLUMN esforco_revisor TEXT COLLATE "C";

UPDATE us
SET modelo_revisor = modelo, esforco_revisor = esforco
WHERE modelo IS NOT NULL AND (papel = 'revisao' OR (papel IS NULL AND status = 'rev'));

UPDATE us
SET modelo_executor = modelo, esforco_executor = esforco
WHERE modelo IS NOT NULL AND (papel = 'implementacao' OR (papel IS NULL AND status IN ('exec', 'done')));
