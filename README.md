# dgo

Lê `data.csv`, valida o e-mail de cada linha e grava os registros na tabela `person` do PostgreSQL. A gravação usa 10 workers, cada um com sua conexão e suas transações em lotes de 10.000 linhas.

Colunas do CSV, nesta ordem:

| coluna | campo |
| --- | --- |
| 0 | nome |
| 1 | data_nascimento (`dd/MM/yyyy`) |
| 2 | profissao |
| 3 | email |

A primeira linha é o cabeçalho e é descartada.

## Pré-requisitos

- Go 1.27.4 (versão do `go.mod`)
- Docker e Docker Compose
- Python 3, para gerar o CSV no Linux (`command/gerar_csv.sh`)
- PowerShell 7 (`pwsh`), só se for usar `command/gerar_csv.ps1`

## 1. Subir o PostgreSQL

Na raiz do projeto (`go/dgo`):

```bash
docker compose up -d
docker compose ps
```

Isso sobe o container `dgo-postgres` na porta `5432`, com:

- usuário `dgo`
- senha `dgo`
- banco `dgo`

Na primeira inicialização, o `schema.sql` é executado e cria a tabela `person`. Os dados ficam no volume `dgo-pgdata`, então sobrevivem a `docker compose down`.

Para ver se o banco ficou pronto:

```bash
docker compose logs -f postgres
```

Espere a linha `database system is ready to accept connections` e saia com Ctrl+C.

## 2. Gerar o CSV

Para um teste pequeno, grave direto em `data.csv`:

```bash
./command/gerar_csv.sh -t 1000 -o data.csv
```

Para o arquivo completo (5.000.000 de linhas):

```bash
./command/gerar_csv.sh -o data.csv
```

Com PowerShell:

```bash
pwsh ./command/gerar_csv.ps1 -Total 1000 -Saida data.csv
```

`data.csv` está no `.gitignore`.

## 3. Rodar o programa

```bash
go run .
```

A conexão padrão é `postgres://dgo:dgo@localhost:5432/dgo?sslmode=disable`. Para usar outro banco, defina `DATABASE_URL`:

```bash
DATABASE_URL="postgres://usuario:senha@host:5432/banco?sslmode=disable" go run .
```

Ao final, o programa imprime o total:

```
inseridos: 5000000 | ignorados: 0
```

`ignorados` conta os e-mails que já existiam e as datas inválidas. Se algum worker falhar, o programa mostra o erro e sai com código 1.

Para medir o tempo:

```bash
go build -o dgo . && time ./dgo
```

## 4. Conferir os dados

Pelo `psql` dentro do container:

```bash
docker compose exec postgres psql -U dgo -d dgo -c "SELECT COUNT(*) FROM person;"
docker compose exec postgres psql -U dgo -d dgo -c "SELECT * FROM person LIMIT 10;"
```

Ou abra o shell interativo:

```bash
docker compose exec postgres psql -U dgo -d dgo
```

Dentro do `psql`, `\dt` lista as tabelas, `\d person` mostra a estrutura, e `\q` sai.

## 5. Rodar de novo ou limpar

- **Rodar de novo com o mesmo CSV:** os e-mails já existem, então o programa grava 0 e mostra todos como `ignorados`. Isso é o esperado.
- **Zerar só a tabela:**

  ```bash
  docker compose exec postgres psql -U dgo -d dgo -c "TRUNCATE person RESTART IDENTITY;"
  ```

- **Parar o container e manter os dados:**

  ```bash
  docker compose down
  ```

- **Apagar tudo (container e dados):**

  ```bash
  docker compose down -v
  ```

  Na próxima subida, o `schema.sql` roda de novo, porque o volume está vazio.

## Regenerar o código do sqlc

Depois de mudar `schema.sql` ou `query.sql`, regere o pacote `store`. Use o sqlc v1.31.1, que é a versão do cabeçalho dos arquivos gerados:

```bash
sqlc generate -f internal/store/sqlc.yml
```

Os arquivos em `internal/store/store/` são gerados. Não edite à mão.

## Estrutura

```
main.go                       leitor do CSV, workers e gravação
command/                      geradores de CSV (sh e ps1)
docker-compose.yml            PostgreSQL 16
internal/store/schema.sql     tabela person
internal/store/query.sql      query CreatePerson
internal/store/sqlc.yml       configuração do sqlc
internal/store/store/         código gerado pelo sqlc
```
