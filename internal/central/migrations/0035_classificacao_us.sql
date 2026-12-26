-- Classificação opcional por ciclo. O ciclo corrente da US continua mutável.
-- orq:leitor-minimo 17
-- orq:escritor-minimo 34

CREATE TABLE us_classificacao (
    projeto TEXT COLLATE "C" NOT NULL,
    ref BIGINT NOT NULL,
    ciclo BIGINT NOT NULL CHECK (ciclo > 0),
    dono_id TEXT COLLATE "C" NOT NULL,
    versao INTEGER NOT NULL CHECK (versao IN (1, 2)),
    onda_id BIGINT NOT NULL REFERENCES onda(id),
    complexidade TEXT COLLATE "C" NOT NULL,
    fluxo TEXT COLLATE "C" NOT NULL,
    justificativa TEXT COLLATE "C" NOT NULL CHECK (length(justificativa) BETWEEN 1 AND 1024),
    origem TEXT COLLATE "C" NOT NULL CHECK (origem ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    registrado_em TEXT COLLATE "C" NOT NULL,
    PRIMARY KEY (projeto, ref, ciclo, dono_id, versao),
    FOREIGN KEY (projeto, ref) REFERENCES us(projeto, ref),
    CHECK ((complexidade, fluxo) IN (('simples','direto'), ('media','roteiro'), ('alta','antecipado'))),
    CHECK (versao = 1 OR complexidade = 'alta')
);
