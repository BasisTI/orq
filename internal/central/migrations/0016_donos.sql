-- Papéis (US #57): toda onda tem um dono, o usuário que a criou, e o coordenador guarda quem o
-- registrou. As ondas que já existem vão ao usuário mais antigo; numa instalação ainda sem
-- usuário, ao primeiro que for criado. Onda sem dono só o Gerente vê. Um binário anterior não abre
-- o banco: leria sem o recorte por dono, mostrando tudo a todos, e criaria ondas sem dono.
--
-- orq:leitor-minimo 16
-- orq:escritor-minimo 16

ALTER TABLE onda ADD COLUMN dono_id TEXT COLLATE "C" REFERENCES usuario(id);
CREATE INDEX onda_dono ON onda(dono_id);
ALTER TABLE coordenador ADD COLUMN registrado_por TEXT COLLATE "C" REFERENCES usuario(id);

UPDATE onda SET dono_id = (SELECT id FROM usuario ORDER BY criado_em, id LIMIT 1);
