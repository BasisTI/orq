-- Motivo de máquina offline (US #130): guarda quando uma máquina autenticada tenta falar com
-- uma versão antiga da API (cliente_desatualizado), para a Central distinguir incompatibilidade de
-- versão (precisa orq upgrade) de timeout de heartbeat. Só acrescenta colunas nulas na tabela
-- maquina: leitores de schema 17+ e escritores de schema 19+ seguem compatíveis.
--
-- orq:leitor-minimo 17
-- orq:escritor-minimo 19

ALTER TABLE maquina ADD COLUMN erro_api_versao INTEGER;
ALTER TABLE maquina ADD COLUMN erro_api_servidor INTEGER;
ALTER TABLE maquina ADD COLUMN erro_api_em TEXT COLLATE "C";
