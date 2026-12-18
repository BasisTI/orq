-- Compatibilidade de versões da API por máquina e componente (US #151).
-- Separa a versão observada no pulso do daemon (api_pulso_versao) da versão usada pela CLI e
-- isola o diagnóstico de recusas (maquina_api_diagnostico) do estado operacional da máquina.
-- Estritamente aditiva: leitores de schema 17+ e escritores de schema 19+ seguem compatíveis.
--
-- orq:leitor-minimo 17
-- orq:escritor-minimo 19

ALTER TABLE maquina ADD COLUMN api_pulso_versao INTEGER;
ALTER TABLE maquina ADD COLUMN api_pulso_em TEXT COLLATE "C";

CREATE TABLE maquina_api_diagnostico (
	maquina_id      BIGINT NOT NULL REFERENCES maquina(id) ON DELETE CASCADE,
	componente      TEXT COLLATE "C" NOT NULL,
	situacao        TEXT COLLATE "C" NOT NULL,
	versao_cliente  INTEGER NOT NULL,
	versao_servidor INTEGER NOT NULL,
	observado_em    TEXT COLLATE "C" NOT NULL,
	PRIMARY KEY (maquina_id, componente)
);
