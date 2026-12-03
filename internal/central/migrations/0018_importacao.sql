-- Importação do central.db do SQLite (US #125): o que cada máquina já importou, para rodar de novo
-- não duplicar nada nem trazer de volta o que o servidor removeu depois. Só o orq servidor
-- importar a usa. Tabela nova: quem tem o schema 17 segue lendo e escrevendo o resto.
--
-- orq:leitor-minimo 17
-- orq:escritor-minimo 17

CREATE TABLE importacao (
  maquina_id   BIGINT NOT NULL REFERENCES maquina(id),
  tabela       TEXT COLLATE "C" NOT NULL,
  -- A identidade da linha na origem (veja internal/central/importacao.go).
  chave        TEXT COLLATE "C" NOT NULL,
  importada_em TEXT COLLATE "C" NOT NULL,
  PRIMARY KEY (maquina_id, tabela, chave)
);
