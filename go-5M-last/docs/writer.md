# Gravação no banco (Writer)

Documento de estudo do projeto `go/5M/dgo2`. Explica como a gravação no PostgreSQL funciona, avalia a versão anterior (`go/dgo`) e registra o que foi aplicado no `dgo2` e o resultado.

Para rodar o projeto passo a passo, veja o [README do dgo2](../go/5M/dgo2/README.md).

---

## 1. Avaliação do `go/dgo` (versão anterior)

### Como ele funciona

1. `sql.Open("pgx", dsn)` cria um **pool** (`*sql.DB`) com até 24 conexões (`SetMaxOpenConns(24)`).
2. Cada um dos 24 workers chama `BeginTx`, que pega **uma conexão do pool** e envia `BEGIN`. A conexão fica presa a esse worker até o `Commit`.
3. Para cada registro, o worker chama `CreatePerson`, que executa `INSERT ... ON CONFLICT (email) DO NOTHING`. Por padrão o `pgx` prepara e guarda o statement em cache por conexão. Cada execução envia Bind, Execute e Sync, e **espera a resposta antes de mandar a próxima linha**.
4. No servidor, cada conexão é um processo (backend). Ele insere a linha na tabela, atualiza **dois índices** (o da chave primária e o `UNIQUE` de `email`) e gera registros no WAL (o log de escrita do PostgreSQL).
5. A cada 10.000 linhas o worker faz `COMMIT`. É aí que o PostgreSQL grava o WAL em disco (`fsync`) antes de responder "ok".

```
BEGIN
  INSERT linha 1   -> espera resposta
  INSERT linha 2   -> espera resposta
  ... (10.000 vezes)
COMMIT              -> grava o WAL em disco, espera confirmar
```

O gargalo é a espera por linha: o tempo de cada `INSERT` é dominado pela ida e volta ao banco (chamadas de sistema e acordar o processo do servidor), mais do que pelo disco.

### O que está bom

- Pool do tamanho dos workers (cada worker usa uma conexão por vez).
- `ON CONFLICT DO NOTHING`: rodar de novo com o mesmo CSV não dá erro.
- Commits em lotes de 10.000: evita um `fsync` por linha.
- Cancelamento por contexto quando um worker falha, e o leitor é o único que fecha o channel.
- O `time.Parse` já acontece nos workers.

### Pontos de atenção

- **Uma ida e volta ao banco por linha.** É o principal custo.
- **`database/sql` converte cada argumento e aloca mais por chamada**, e não oferece `CopyFrom` nem `Batch`.
- **O PostgreSQL roda na mesma máquina** (12 threads) e também usa CPU. 24 workers mais 24 backends disputam as mesmas threads.
- **Transações longas:** 24 transações abertas ao mesmo tempo, cada uma com até 10.000 linhas pendentes.
- **A validação de e-mail só imprime.** O e-mail inválido é impresso, mas continua sendo inserido. E a regex rodando no leitor (uma goroutine só) o deixa mais lento.
- **Um erro no `INSERT` derruba tudo:** o worker faz rollback do lote, chama `cancel()` e o programa sai com código 1.
- Pequenas inconsistências: a mensagem "O arquivo CSV foi lido com sucesso" aparece **antes** da leitura, e o README diz "10 workers" enquanto o código tem 24.

---

## 2. Quatro dúvidas

### 2.1 A transação é desnecessária?

Depende do desenho:

- **No desenho antigo (um `INSERT` por linha), ela é o que mantém a gravação rápida.** No PostgreSQL, todo comando já roda dentro de uma transação. Sem `BEGIN`, cada `INSERT` faz o seu próprio `COMMIT`, com `fsync` por linha. Agrupar 10.000 linhas por transação reduz isso a um `fsync` a cada 10.000 linhas.
- **Com `COPY` ou um `INSERT` de várias linhas por comando, ela vira desnecessária.** Cada comando já é atômico sozinho, então o `BEGIN` e o `COMMIT` explícitos não acrescentam nada. É o que o `dgo2` faz.
- **Ela só volta a ser útil** se você quiser vários comandos atômicos juntos (por exemplo, carga numa tabela temporária e depois o merge) ou usar `SET LOCAL`.

### 2.2 Trocar por conexões ou pool

O `database/sql` já era um pool. O `*sql.DB` é um pool, e a transação é outra coisa: é uma unidade de trabalho que ocupa uma conexão do pool. Elas não são alternativas.

O que vale trocar é o **pool do `database/sql` pelo `pgxpool`**: ele aloca menos por chamada e oferece `CopyFrom` e `Batch` direto.

### 2.3 Trocar `INSERT` por `COPY`

O `COPY` manda muitas linhas em **um único comando**, em streaming, sem parse, bind e ida e volta por linha. É o modo nativo de carga em massa do PostgreSQL.

Cuidados:

- **O `COPY` não aceita `ON CONFLICT`.** Um e-mail repetido derruba o comando inteiro. Soluções: garantir e-mails únicos (o gerador de CSV já garante), fazer o `COPY` numa tabela temporária e depois `INSERT ... SELECT ... ON CONFLICT DO NOTHING`, ou **tirar o `UNIQUE` da coluna** (a escolha do `dgo2`, veja a seção 4).
- O `:copyfrom` do sqlc só funciona com `sql_package: pgx/v5`.

A alternativa que mantém o `ON CONFLICT` e também manda muitas linhas por comando é o **`INSERT ... SELECT FROM unnest(...)`**: cada coluna vai como um array, e o banco monta as linhas. Ele foi implementado e medido, mas não ficou no `dgo2`.

### 2.4 Desativar a confirmação de gravação

Isso é `synchronous_commit = off`. Normalmente o `COMMIT` só responde depois que o WAL foi gravado em disco. Com `off`, ele responde antes, e o banco grava logo depois.

- **Risco:** se o servidor cair, os últimos commits (até cerca de 3 vezes o `wal_writer_delay`, ou seja, uns 600 ms) podem ser perdidos. O banco não corrompe. Numa carga que dá para refazer, é um risco aceitável.
- **Não confunda com `fsync = off`**, que pode corromper o banco. Esse nunca.
- **O ganho é pequeno com lotes grandes.** Com 5 milhões de linhas em lotes de 5.000, são cerca de 1.000 `COMMIT`s. Ele ajudaria muito com commit por linha ou lotes pequenos.
- O `SET LOCAL` só funciona dentro de uma transação. Sem transação, defina no nível da conexão (parâmetro de runtime do `pgx`) ou do usuário (`ALTER ROLE`).

---

## 3. Melhorias possíveis

| # | Melhoria | Por que ajuda | Cuidado | Aplicado |
| :-: | :--- | :--- | :--- | :---: |
| 1 | **Enviar muitas linhas por comando** (`COPY`, `INSERT ... unnest(...)` ou `pgx.Batch`) | Elimina a ida e volta por linha | O `COPY` não tem `ON CONFLICT`. O `unnest` e o `Batch` têm | Sim (só `COPY`; o `unnest` foi medido e removido; `pgx.Batch` não) |
| 1b | **Um `COPY` binário longo por worker** (em vez de um `COPY` por lote) | Menos round-trips; encoding tipado (`date` = `int32`); sem `[]any` por linha | Se o `COPY` falhar, perde **todo** o stream daquele worker; montar o formato `PGCOPY` à mão | Sim |
| 1c | **`FORMAT binary` via `PgConn().CopyFrom`** | Evita o encode genérico do `pool.CopyFrom` + `CopyFromSlice` | Precisa do header/trailer e do layout das tuplas | Sim |
| 2 | **Criar o índice `UNIQUE` de `email` depois da carga** | Construir o índice de uma vez é mais rápido que atualizar 5 milhões de vezes | Falha se houver e-mails repetidos; combina com `COPY` | Não (o `UNIQUE` foi removido de vez, item 9) |
| 3 | **Tabela `UNLOGGED`** (para carga inicial) | Não escreve WAL | Se o banco cair, a tabela é esvaziada. `SET LOGGED` depois reescreve a tabela | Sim |
| 4 | **`pgxpool` no lugar do `database/sql`** | Menos alocação e acesso a `CopyFrom` e `Batch` | Troca de API | Sim |
| 5 | **Calibrar o número de workers** | O PostgreSQL roda na mesma máquina e também usa CPU | Testar 4, 8, 12 e 24 | Mantido em 12 (não calibrado) |
| 6 | **Ajustar o servidor** (`max_wal_size`, `checkpoint_timeout`, `shared_buffers`) | Os padrões do Docker causam checkpoints frequentes durante cargas grandes | Configurar via `command: postgres -c ...` no `docker-compose.yml` | Não |
| 7 | **`synchronous_commit` desligado** | Menos esperas no `COMMIT` | Ganho pequeno com lotes grandes; pode perder os últimos commits num crash | Sim |
| 8 | **Lote maior que 10.000** | Menos commits | Quase não ajuda, e segura a transação por mais tempo | Não |
| 9 | **Tirar o `UNIQUE` do `email`** | O índice de e-mail é o maior custo da carga, e sem ele o `COPY` não falha por repetido | Os repetidos passam a ser gravados; não há mais proteção do banco contra duplicados | Sim |

---

## 4. O que foi aplicado no `dgo2`

### No código

- **`cmd/server/main.go`:** abre o `pgxpool` direto no `main` (DSN fixo), com `MaxConns` igual ao número de workers e `synchronous_commit = off` em cada conexão. Usa N workers (threads da máquina) e um channel de `2*N` lotes. O único print é o `Tempo total`.
- **`internal/utils/writer.go`:** cada worker faz `pool.Acquire`, abre **um** `COPY persons (...) FROM STDIN (FORMAT binary)` com `PgConn().CopyFrom`, serializa os lotes do channel no formato `PGCOPY` (data como `int32` dias desde 2000-01-01) e só fecha o stream no fim. Erros são descartados.
- **`internal/utils/read.go`:** lê o CSV em **uma** goroutine e envia lotes de **5.000** registros (`BatchSize`) no channel. Os lotes alimentam o COPY longo; não abrem um COPY cada um. Linha inválida é descartada.
- **`internal/store/schema.sql`:** a tabela `persons` é `UNLOGGED` e o `email` **não é `UNIQUE`**. Ela é criada só pelo Docker, na primeira subida.
- **Removido:** o pacote Go `internal/store` (`store.go` e seus testes), os modos `unnest` e `copy` escolhidos por `WRITER_MODE` e a variável `DATABASE_URL`.
- **`docker-compose.yml`** e **`README.md`** do `dgo2`: PostgreSQL 16 e o passo a passo para rodar e conferir os dados.

### Decisões

- **Um `COPY` binário por worker.** Menos round-trips do que um `COPY` por lote, e o encode tipado evita `[]any`/`time.Time` no caminho do `pgx.CopyFrom`.
- **`email` sem `UNIQUE`.** O CSV real terá e-mails repetidos, e o `COPY` não aceita `ON CONFLICT`. Mantendo o `UNIQUE`, um repetido derrubaria o stream inteiro daquele worker. Sem o índice, os repetidos são gravados. O custo é que o banco deixa de proteger contra duplicados.
- **Sem transação explícita.** O `COPY` já é um comando atômico: se falhar, nada daquele worker entra (todo o stream, não só o último lote).
- **Erros descartados.** Se o `COPY` falhar, as linhas daquele worker não entram, sem aviso. Por isso a conferência da contagem na tabela (README, seção 5) é obrigatória.

### COPY binário (detalhe)

O stream enviado a cada worker tem:

1. **Header** (19 bytes): `PGCOPY\n\xff\r\n\0` + flags `0` + extensão `0`
2. **Tuplas:** para cada linha válida, `int16` com 4 colunas e, por campo, `int32` tamanho + bytes (`date` tem tamanho 4 e valor = dias desde 2000-01-01)
3. **Trailer:** `int16` `0xFFFF`

O `io.Pipe` liga o goroutine que serializa ao `PgConn().CopyFrom`, que lê o stream até o pipe fechar.

### Comportamentos que mudaram

- **Rodar duas vezes duplica as linhas.** Sem o `UNIQUE`, nada recusa a segunda carga. Faça `TRUNCATE` antes de cada carga.
- **O programa não cria a tabela.** Se ela não existir, todos os `COPY` falham em silêncio e a tabela fica vazia (não existe).
- **Linhas inválidas do CSV** (data inválida, número de campos errado, aspas) são descartadas sem aviso.

---

## 5. Medições

Mesma máquina (i7-1355U, 12 threads), arquivo `data.csv` com 5 milhões de registros, tabela vazia antes de cada execução, 12 workers, lote de 5.000.

**Cuidado ao ler os números:** o Docker não estava ativo nesta máquina quando as medições foram feitas, então elas usaram um PostgreSQL 16 temporário (binário embutido, configuração padrão), rodando na mesma máquina. Os valores absolutos podem ser diferentes no container do projeto. Use-os para comparar as versões entre si.

| Versão | Execuções | Tempo total |
| :--- | :--- | :--- |
| **Antes:** `go/dgo` (um `INSERT` por linha, transações de 10.000, 24 workers, `database/sql`, tabela comum, `synchronous_commit` padrão, `encoding/csv`) | 1 | 68,1 s |
| `unnest`, com PK e `UNIQUE` | 3 | 16,1 s, 22,0 s e 21,9 s |
| `COPY`, com PK e `UNIQUE` | 3 | 11,9 s, 12,3 s e 11,7 s |
| **Atual:** `COPY`, só com a PK (sem `UNIQUE`) | 3 | 3,5 s, 5,8 s e 6,1 s |

Experimento intermediário, com a versão anterior do programa em modo `COPY` e a tabela sem o índice de e-mail: 3,3 s e 3,4 s (2 execuções). Tirando também a PK, foram 6,9 s e 7,0 s (2 execuções).

O que dá para concluir:

- **O índice `UNIQUE` do e-mail era a maior parte do tempo.** Com ele, o `COPY` levava cerca de 12 s. Sem ele, ficou entre 3,3 s e 6,1 s.
- **A variação entre execuções é grande** (de 3,5 s a 6,1 s na versão atual). A primeira execução numa tabela recém-criada foi a mais rápida, e as seguintes foram mais lentas. Uma hipótese, que não foi verificada, é que o banco ainda estava gravando em disco as páginas da execução anterior. Para um número confiável, seria preciso repetir mais vezes e com o container do projeto.
- **Sem nenhum índice ficou mais lento** (6,9 s) que só com a PK (3,3 s), o que não é o esperado. Não foi investigado, e a variação acima pode explicar parte disso.
- **A meta de 2 s não foi atingida.** A leitura do CSV sozinha leva pouco mais de 1 s (veja `Read.md`), e a gravação ainda leva de 2 a 5 s além disso.
- Em todas as execuções entraram exatamente 5.000.000 de registros. O `data.csv` atual não tem e-mails repetidos (conferido), então o comportamento com repetidos não foi exercitado nas medições.

---

## 6. Testes

Os testes automatizados cobrem a leitura em lotes, o parse de linha/data, a validação de e-mail e o layout do COPY binário (`pgDateDays`, `appendRow`) em `internal/utils`, sem banco (`go test ./...`).

Os testes de integração que existiam para o pacote `store` foram removidos junto com ele. A gravação de ponta a ponta no banco continua sendo conferência manual (README, seção 5): contagem de linhas, tabela `UNLOGGED`, amostra por e-mail e intervalo de datas.

---

## 7. O que ficou de fora e próximos passos

Já aplicados depois das medições da seção 5: **um COPY binário longo por worker** e encode sem `[]any` (seção 4).

Próximos passos possíveis, **um de cada vez, medindo**:

- **Tirar a validação de e-mail do hot path** (o CSV gerado já é válido).
- **Reduzir alocação no parse** (`Register` sem `time.Time`/`string` por linha, ou dias `int32` direto).
- **Ajustes do servidor** (`max_wal_size`, `checkpoint_timeout`, `shared_buffers`) via `command: postgres -c ...` no `docker-compose.yml`.
- **Calibrar os workers** (4, 8, 12 e 24).
- **Tirar a PK**: a medição com e sem PK ficou inconclusiva (veja acima).
