-- name: CreatePerson :exec
INSERT INTO persons (nome, data_nascimento, profissao, email)
VALUES (sqlc.arg(nome), sqlc.arg(data_nascimento), sqlc.arg(profissao), sqlc.arg(email));
