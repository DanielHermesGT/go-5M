-- UNLOGGED: a tabela não escreve WAL, o que acelera a carga inicial.
-- Se o banco cair, o PostgreSQL esvazia a tabela na recuperação, e ela
-- não é replicada. Use SET LOGGED depois da carga se os dados precisarem durar.
--
-- Sem PK e sem UNIQUE: nenhum índice é atualizado durante o COPY, e um e-mail
-- repetido não derruba o lote. Os repetidos são gravados.
CREATE UNLOGGED TABLE IF NOT EXISTS persons (
    nome            TEXT NOT NULL,
    data_nascimento DATE NOT NULL,
    profissao       TEXT NOT NULL,
    email           TEXT NOT NULL
);
