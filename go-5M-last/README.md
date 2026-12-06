# dgo2

Lê o `data.csv` (5 milhões de linhas) e grava os registros na tabela `persons` do PostgreSQL, o mais rápido possível.

O fluxo é:

```
data.csv -> Read (1 goroutine, lotes de 5.000) -> channel -> N workers -> 1 COPY binário/worker -> PostgreSQL
```

Cada worker pega **uma conexão** (`Acquire`), abre **um** `COPY ... FORMAT binary` e vai serializando os lotes nesse stream até o channel fechar. O código é direto de propósito: a conexão é aberta no `main`, e o `COPY` está no próprio worker (`internal/utils/writer.go`). Para o raciocínio por trás das escolhas, veja [docs/writer.md](docs/writer.md).

**O programa só imprime o `Tempo total`.** Linhas inválidas do CSV e erros do `COPY` são descartados em silêncio, então o jeito de saber se deu certo é conferir a tabela (seção 5).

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
- Python 3, para gerar o CSV (`command/gerar_csv.sh`)

Todos os comandos abaixo partem da pasta `go/5M/dgo2`, salvo quando dito o contrário.

## 1. Subir o PostgreSQL

```bash
docker compose up -d
docker compose ps
```

Isso sobe o container `dgo2-postgres` na porta `5432`, com:

- usuário `dgo`
- senha `dgo`
- banco `dgo`

Essa conexão está fixa na constante `dsn` do `cmd/server/main.go`. Para usar outro banco, mude essa constante.

Espere o status ficar `healthy` em `docker compose ps`. Para acompanhar a inicialização:

```bash
docker compose logs -f postgres
```

Espere a linha `database system is ready to accept connections` e saia com Ctrl+C.

## 2. Criar a tabela

A tabela é criada **só pelo Docker**, na primeira subida do container: o PostgreSQL executa o `internal/store/schema.sql` (o arquivo é montado em `/docker-entrypoint-initdb.d/`). Isso só acontece quando o volume está vazio. **O programa não cria a tabela.**

Características da tabela:

- **`UNLOGGED`:** ela não escreve WAL, o que acelera a carga. O custo é que, se o banco cair de forma abrupta, o PostgreSQL esvazia a tabela na recuperação. Ela sobrevive a um desligamento normal (`docker compose down`).
- **Sem chave primária e sem `UNIQUE`:** nenhum índice é atualizado durante o `COPY`, e e-mails repetidos são gravados normalmente. Por isso a tabela não tem `id`.

Para conferir que a tabela existe e é `UNLOGGED`:

```bash
docker compose exec postgres psql -U dgo -d dgo -c "\d persons"
docker compose exec postgres psql -U dgo -d dgo -c "SELECT relname, CASE relpersistence WHEN 'u' THEN 'UNLOGGED' WHEN 'p' THEN 'LOGGED' END AS tipo FROM pg_class WHERE relname = 'persons';"
```

Resultado esperado da segunda consulta:

```
 relname |   tipo
---------+----------
 persons | UNLOGGED
```

A consulta `\d persons` não deve mostrar índice nenhum. Se mostrar `persons_pkey` ou `persons_email_key`, o volume foi criado com uma versão antiga do schema. Para corrigir:

```bash
# apaga tudo e recria a tabela do zero (seção 7)
docker compose down -v && docker compose up -d
```

## 3. Gerar o CSV

O programa lê o arquivo `data.csv` da **pasta onde ele é executado**. Vamos usar `cmd/server/`.

Para um teste pequeno (1.000 linhas):

```bash
bash command/gerar_csv.sh -t 1000 -o cmd/server/data.csv
```

Para o arquivo completo (5.000.000 de linhas, cerca de 368 MB):

```bash
bash command/gerar_csv.sh -o cmd/server/data.csv
```

O `data.csv` está no `.gitignore`.

## 4. Rodar o programa

A tabela precisa estar vazia (veja a seção 6). Depois:

```bash
cd cmd/server
go run .
```

Ao final, o programa imprime só o tempo:

```
Tempo total: 3.470330966s
```

(O tempo é só um exemplo; depende da máquina e do banco.)

Para medir o tempo com o binário já compilado:

```bash
go build -o /tmp/dgo2 . && /tmp/dgo2
```

O binário lê o `data.csv` da pasta atual, então rode-o a partir de `cmd/server/` (ou de outra pasta que tenha o `data.csv`).

## 5. Conferir se os dados chegaram na tabela

Como o programa não mostra erros, a contagem na tabela é a forma de saber se deu certo. Todos os comandos abaixo usam o `psql` dentro do container, a partir da pasta `go/5M/dgo2`.

**1. A quantidade de linhas do CSV (sem o cabeçalho):**

```bash
echo $(( $(wc -l < cmd/server/data.csv) - 1 ))
```

Para o arquivo completo: `5000000`.

**2. A quantidade de linhas na tabela, que deve ser igual:**

```bash
docker compose exec postgres psql -U dgo -d dgo -c "SELECT COUNT(*) FROM persons;"
```

Se a tabela ficou com menos linhas, alguma linha do CSV foi descartada (data inválida, e-mail fora do formato `algo@algo.algo`, número de campos errado ou aspas) ou algum `COPY` falhou. Se ficou com `0`, veja "Problemas comuns".

**3. E-mails repetidos** (como o `email` não é `UNIQUE`, os repetidos ficam na tabela):

```bash
docker compose exec postgres psql -U dgo -d dgo -c "SELECT COUNT(*) AS linhas, COUNT(DISTINCT email) AS emails_unicos FROM persons;"
```

O CSV gerado por `gerar_csv.sh` não tem e-mails repetidos, então os dois números saem iguais. Num CSV com repetidos, `linhas` é maior que `emails_unicos`.

**4. Uma linha específica, para comparar com o CSV:**

Como são 12 workers gravando lotes ao mesmo tempo, as linhas não entram na ordem do arquivo. Por isso, compare pelo e-mail. Este exemplo usa a primeira linha de dados do CSV (a linha 1 é o cabeçalho):

```bash
sed -n 2p cmd/server/data.csv
EMAIL=$(sed -n 2p cmd/server/data.csv | cut -d, -f4)
docker compose exec postgres psql -U dgo -d dgo -c "SELECT nome, data_nascimento, profissao, email FROM persons WHERE email = '$EMAIL';"
```

O nome, a profissão e o e-mail devem ser iguais aos do CSV, e a data aparece no formato `aaaa-mm-dd` (no CSV ela é `dd/mm/aaaa`).

**5. As datas estão no intervalo que o gerador usa (1950-01-01 a 2010-12-31):**

```bash
docker compose exec postgres psql -U dgo -d dgo -c "SELECT MIN(data_nascimento), MAX(data_nascimento) FROM persons;"
```

**6. Tamanho da tabela (opcional):**

```bash
docker compose exec postgres psql -U dgo -d dgo -c "SELECT pg_size_pretty(pg_total_relation_size('persons'));"
```

Para a carga de 5 milhões de linhas, fica na casa de 1 GB.

Para abrir o shell interativo do `psql`:

```bash
docker compose exec postgres psql -U dgo -d dgo
```

Dentro dele, `\dt` lista as tabelas, `\d persons` mostra a estrutura, e `\q` sai.

## 6. Rodar de novo

Sem o `UNIQUE`, o `COPY` não recusa nada: **rodar duas vezes com o mesmo CSV grava tudo duas vezes** (10 milhões de linhas). Zere a tabela antes de cada nova carga:

```bash
docker compose exec postgres psql -U dgo -d dgo -c "TRUNCATE persons RESTART IDENTITY;"
```

## 7. Parar e limpar

- **Parar o container e manter os dados:**

  ```bash
  docker compose down
  ```

- **Apagar tudo (container e dados):**

  ```bash
  docker compose down -v
  ```

  Na próxima subida, o `schema.sql` roda de novo, porque o volume está vazio.

## Testes

Testes de unidade (leitura em lotes, parse de linha e de data). Não precisam de banco:

```bash
go test ./...
```

## Problemas comuns

| Sintoma | Causa provável | O que fazer |
| --- | --- | --- |
| `failed to connect to the docker API ... is the daemon running?` | O serviço do Docker não está ativo | No Linux: `sudo systemctl start docker` |
| `port is already allocated` ao subir o container | Outro PostgreSQL ou o container do projeto `go/dgo` usa a porta `5432` | Pare o outro (`docker compose down` na pasta dele) ou troque a porta em `docker-compose.yml` e a constante `dsn` |
| O programa termina com `panic: ... connection refused` | O container ainda está subindo | Espere o status `healthy` em `docker compose ps` |
| O programa termina com `panic: open data.csv: no such file or directory` | O programa foi executado fora da pasta do `data.csv` | Rode a partir de `cmd/server/` ou gere o CSV lá (seção 3) |
| A tabela ficou com `0` linhas e o programa não mostrou erro | A tabela `persons` não existe (os erros do `COPY` são descartados) | Confira com `\d persons` (seção 2). Se não existir, `docker compose down -v && docker compose up -d` |
| A tabela ficou com menos linhas que o CSV | Linhas inválidas (data inválida, e-mail fora do formato, número de campos errado ou aspas) são descartadas em silêncio | Confira o CSV |
| A tabela ficou com o dobro de linhas | A carga rodou duas vezes sem `TRUNCATE` | `TRUNCATE` (seção 6) |

## Estrutura

```
cmd/server/main.go             abre o pool, liga leitor e workers
internal/utils/read.go         leitura do CSV em lotes
internal/utils/parse.go        parse da linha e da data (sem encoding/csv)
internal/utils/writer.go       workers: 1 COPY binário longo por conexão
internal/store/schema.sql      tabela persons (UNLOGGED, sem PK e sem UNIQUE), usada pelo Docker
internal/model/register.go     struct Register
command/                       geradores de CSV (sh e ps1)
docker-compose.yml             PostgreSQL 16
```

`internal/store/query.sql` e `sqlc.yml` são da configuração antiga do sqlc e não são usados pela gravação atual, que fala direto com o `pgx`.
