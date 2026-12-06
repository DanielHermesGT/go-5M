# Postgres: WAL, LOGGED/UNLOGGED, docker-compose e COPY

Documento de estudo para o desafio de carga massiva (CSV → PostgreSQL).

Objetivo: entender **o que cada escolha acelera**, **o que pode ser perdido**, e **como montar o compose e o COPY com consciência** — tanto no lab quanto em cenários de produção.

Relacionado: [IO.md](IO.md) (goroutines, canais, paralelismo no app).

---

## Sumário

1. [O que o Postgres faz quando você grava](#1-o-que-o-postgres-faz-quando-você-grava)
2. [LOGGED vs UNLOGGED (a tabela)](#2-logged-vs-unlogged-a-tabela)
3. [O que é o `command:` do compose](#3-o-que-é-o-command-do-compose)
4. [Opções do `command`, em português humano](#4-opções-do-command-em-português-humano)
5. [Como as três coisas se encaixam](#5-como-as-três-coisas-se-encaixam)
6. [Julgamento simples](#6-julgamento-simples)
7. [O que colocar no compose (guia rápido)](#7-o-que-colocar-no-compose-guia-rápido)
8. [Três composes de referência](#8-três-composes-de-referência)
9. [Checklist mental antes de copiar um `-c`](#9-checklist-mental-antes-de-copiar-um--c)
10. [Resumo](#10-resumo)
11. [COPY (carga em massa e formato binário)](#11-copy-carga-em-massa-e-formato-binário) — inclui [texto vs binário](#111a-texto-vs-binário--o-que-significa-de-verdade)

---

## 1. O que o Postgres faz quando você grava

Imagine um **caderno de notas** (a **tabela**) e um **diário de bordo obrigatório** (o **WAL**).

Quando você faz `INSERT` / `COPY` numa tabela normal (**LOGGED**):

1. Postgres anota a mudança no **diário** (WAL)
2. Depois aplica no **caderno** (páginas da tabela na memória/disco)
3. De tempos em tempos faz um **checkpoint**: “já passei tudo a limpo, posso rasgar páginas velhas do diário”

### Por que o diário existe?

Se a luz cair no meio da gravação, o caderno pode ficar pela metade. Na volta, o Postgres lê o diário e reconstrói o que estava confirmado.

**WAL = Write-Ahead Log = “escreve no diário ANTES”.**  
É a proteção contra queda. Também é o que mais custa I/O numa carga grande.

### Analogia rápida

| Peça no Postgres | Na analogia | Função |
| --- | --- | --- |
| Tabela (heap / páginas) | Caderno de notas | O dado “visível” |
| WAL | Diário de bordo | Registro ordenado do que mudou, para recovery |
| `shared_buffers` | Mesa de trabalho na RAM | Páginas quentes sem ir ao armário (disco) o tempo todo |
| Checkpoint | Passar a limpo e rasgar páginas velhas do diário | Sincroniza páginas sujas e libera WAL antigo |
| `COMMIT` com `synchronous_commit=on` | Só dizer “ok” depois de carimbar o diário no cofre | Durabilidade imediata |
| `COMMIT` com `synchronous_commit=off` | Dizer “ok” e carimbar o diário logo em seguida | Mais rápido; janela curta de perda |

---

## 2. LOGGED vs UNLOGGED (a tabela)

Isso **não** é do `docker-compose`. É do `CREATE TABLE` / `ALTER TABLE`.

| Tipo | Diário (WAL)? | Se o Postgres cair feio? | Replicação física | Velocidade |
| --- | --- | --- | --- | --- |
| **LOGGED** (padrão) | Sim, cada mudança | Dados confirmados voltam | Sim (entra no WAL) | Mais lento |
| **UNLOGGED** | Não (para essa tabela) | Tabela pode **zerar** | Não | Mais rápido |

### Analogia

- **LOGGED** = caderno + diário. Seguro, mais trabalho.
- **UNLOGGED** = só o caderno na mesa. Rápido. Apagão → pode perder o caderno inteiro.

Exemplos SQL:

```sql
-- criar já sem WAL de dados
CREATE UNLOGGED TABLE persons (...);

-- ou alternar (rápido com tabela vazia; com dados, SET LOGGED reescreve tudo)
ALTER TABLE persons SET UNLOGGED;
ALTER TABLE persons SET LOGGED;   -- paga o WAL que foi evitado antes
```

### Quando UNLOGGED faz sentido

- staging / carga que você refaz do CSV
- benchmark
- dado derivado (dá para regenerar)

### Quando NÃO

- saldo, pedido, qualquer coisa que não pode sumir
- se for a única cópia do dado
- se você depende de replicação / standby físico para essa tabela

### No desafio vs produção

- **Desafio:** o CSV é a fonte. Perder a tabela e recarregar = ok → UNLOGGED é aceitável.
- **Produção “fonte da verdade”:** geralmente **LOGGED**.
- **Padrão intermediário:** carregar em staging UNLOGGED → validar → copiar/promover para tabela LOGGED (ou `SET LOGGED` no fim, ciente do custo).

---

## 3. O que é o `command:` do compose

```yaml
command:
  - "postgres"
  - "-c"
  - "shared_buffers=2GB"
```

Isso só significa: “ao subir, rode o Postgres com esta config”.

`-c nome=valor` = uma linha de `postgresql.conf`.

Equivalente em shell:

```bash
postgres -c shared_buffers=2GB -c max_wal_size=8GB ...
```

**Importante:**

- Não cria tabela.
- Não define UNLOGGED/LOGGED.
- Só mexe em **como o servidor se comporta** (memória, frequência de checkpoint, se espera disco no commit, etc.).

Outras partes do compose (não são `command`, mas entram no mesmo raciocínio):

| Bloco | Função |
| --- | --- |
| `environment` (`POSTGRES_USER`, etc.) | Credenciais / DB criados **só na 1ª init do volume** |
| `POSTGRES_INITDB_ARGS: "--locale=C"` | Locale `C` = collation mais barata (bom em lab; cuidado se precisar ordenar “como humano”) |
| `ports` | Expõe o banco no host (`5432:5432`) |
| `volumes` nomeado | Persiste dados entre `down` / `up` |
| bind em `initdb.d` | Roda `schema.sql` **só com volume vazio** |
| `healthcheck` (`pg_isready`) | Evita o app conectar antes do banco aceitar conexões |

Pegadinha clássica: mudar `schema.sql` e dar `up` de novo **não** recria a tabela se o volume já existe. Para zerar: `docker compose down -v`.

---

## 4. Opções do `command`, em português humano

Pense em **3 grupos**.

### A) Memória (menos disco no meio do caminho)

#### `shared_buffers`

“Guarda X das páginas da tabela na RAM.”  
Se a carga cabe na memória, ele escreve menos no disco o tempo todo.  
É o cache interno do Postgres — **não é WAL**.

| Contexto | Valor típico de lab |
| --- | --- |
| Máquina apertada | `512MB`–`1GB` |
| Lab confortável (≥8–16 GB RAM) | `1GB`–`2GB` |

Regra grossa: não coma a RAM do host (app Go + SO também precisam de memória).  
`shared_buffers` grande demais + pouco RAM = swap = morte de performance.

#### `effective_cache_size` (opcional)

Não aloca memória. É uma **dica ao planner**: “o SO provavelmente cacheia cerca de X”.  
Ajuda planos de SELECT; quase irrelevante no `COPY` puro.

---

### B) WAL e checkpoint (importam de verdade em tabela LOGGED)

Se a tabela for **UNLOGGED**, quase não gera WAL de dados → esses knobs ajudam **pouco** na carga.  
Se for **LOGGED** (ou se você cria índices com WAL), eles importam muito.

#### `max_wal_size`

“Deixa o diário crescer até X antes de forçar limpeza.”

- Diário pequeno → fica parando para checkpoint → carga engasga.
- Diário grande → carga mais lisa; se cair, recovery pode demorar mais.

#### `min_wal_size`

“Já deixa espaço de diário pré-reservado.”  
Evita criar/apagar arquivo de WAL sem parar. Detalhe de eficiência.

#### `checkpoint_timeout`

“No máximo a cada X tempo faça checkpoint por tempo.”  
Padrão costuma ser ~5 min. Em carga longa, `15min` / `30min` = menos interrupção.

Trade-off: timeout alto → carga mais lisa; crash no meio → mais WAL para reaplicar.

#### `checkpoint_completion_target`

“Espalha a limpeza no tempo, não despeja disco de uma vez.”  
`0.9` é o valor clássico para evitar pico de I/O.

#### `wal_buffers`

Buffer em memória para o WAL antes de ir a disco. Ajuste fino de escrita.  
Em lab de bulk, valores como `16MB`–`128MB` aparecem bastante.

#### `wal_compression` (ex.: `lz4`)

Comprime o diário: menos I/O, um pouco mais de CPU.  
Útil quando WAL é gargalo de disco e sobra CPU. Com UNLOGGED, impacto cai.

---

### C) Durabilidade do “ok, gravei” (cuidado)

#### `synchronous_commit`

| | `on` (padrão) | `off` |
| --- | --- | --- |
| Resposta ao cliente | depois do fsync do WAL | assim que o commit está em memória |
| Velocidade | mais lento | mais rápido |
| Crash logo após o “ok” | commits confirmados ficam | pode perder os **últimos** commits (~centenas de ms) |
| Corrompe o banco? | não | **não** |

Pode setar:

- no servidor (`-c synchronous_commit=off`) → afeta **todas** as conexões
- por conexão / sessão no app (`SET synchronous_commit = off` ou `RuntimeParams` do pgx)

Não confundir:

| Setting | Risco |
| --- | --- |
| `synchronous_commit=off` | pode perder commits recentes |
| tabela `UNLOGGED` | pode **zerar a tabela** no crash |
| `fsync=off` | pode **corromper** o banco — **nunca use** |

Com poucos commits (ex.: 1 `COPY` longo por worker) e tabela UNLOGGED, o ganho de `synchronous_commit=off` costuma ser **pequeno**. Ele brilha mais com muitos commits pequenos em tabela LOGGED.

---

### D) Outras opções que você pode colocar

Estas aparecem em tunings de carga, mas **não são o núcleo do COPY**. Use com intenção.

| Opção | Para que serve | Quando considerar | Cuidado |
| --- | --- | --- | --- |
| `maintenance_work_mem` | Memória para `CREATE INDEX`, `VACUUM`, `ALTER` | Recriar PK/UNIQUE depois da carga | Várias sessões × valor alto = RAM demais |
| `work_mem` | Sort/hash por operação em queries | SELECT/analytics depois | Pouco efeito no COPY; alto × muitas queries estoura RAM |
| `effective_io_concurrency` | Dica ao planner sobre I/O paralelo | Leituras em SSD (ex. `200`) | Quase não mexe no COPY |
| `max_worker_processes` | Teto de processos worker do servidor | Paralelismo geral | Precisa combinar com outros tetos |
| `max_parallel_workers` | Teto de workers paralelos de query/manutenção | Build de índice / queries paralelas | Disputa CPU com o app |
| `max_parallel_maintenance_workers` | Paralelismo em manutenção (índice) | Pós-carga com índice grande | Também limitado pelos tetos acima |
| `max_connections` | Limite de conexões | Precisa caber workers + admin | Cada conexão custa memória |
| `random_page_cost` | Custo estimado de I/O aleatório | Planner em SSD (ex. `1.1`) | Só planner |
| `effective_cache_size` | Estimativa de cache do SO | Planner | Não aloca memória |
| `autovacuum` / custos do autovacuum | Limpeza automática | Lab às vezes ajusta; prod normalmente ligado | Desligar esquece e deixa tabela inchada |
| `full_page_writes` | Proteção extra no WAL após checkpoint | Quase nunca mexer no começo | Desligar é arriscado |
| `commit_delay` | Agrupa fsyncs de commits | Raro | Prefira entender `synchronous_commit` antes |
| `locale=C` via `POSTGRES_INITDB_ARGS` | Collation barata | Benchmark / dados técnicos | Ordenação “humana” (acentos) muda |

---

## 5. Como as três coisas se encaixam

```
Seu app faz COPY
        │
        ▼
┌───────────────────┐
│ Tabela LOGGED?    │──sim──► escreve no WAL (diário)
│ ou UNLOGGED?      │         + atualiza páginas
└─────────┬─────────┘
          │ não (UNLOGGED)
          ▼
   só atualiza páginas (sem diário dessa tabela)

No COMMIT:
  synchronous_commit=on  → espera diário no disco
  synchronous_commit=off → responde antes

De vez em quando:
  checkpoint → passa páginas sujas pro disco, recicla WAL
```

### Camadas de risco (do menos grave ao mais grave)

1. **`synchronous_commit=off`** — pode perder últimos commits confirmados. Banco não corrompe.
2. **Tabela `UNLOGGED`** — crash pode zerar a tabela. Não replica.
3. **`fsync=off`** — pode corromper o cluster. Não use.
4. **Sem PK/UNIQUE durante a carga** — não é perda por crash; é risco de duplicata/inconsistência lógica.

### Para o desafio típico rápido

1. Tabela **UNLOGGED** → pouquíssimo WAL de dados
2. `shared_buffers` alto → páginas cabem na RAM
3. `synchronous_commit=off` → quase irrelevante se há poucos commits / pouco WAL
4. `max_wal_size` etc. → viram importantes se você for **LOGGED** ou criar índices com WAL

Por isso o projeto de referência (`GO-5M-main-ism`) tunou o compose **e** ainda usa UNLOGGED: ele quer o máximo absoluto no lab. **Não é config de produção padrão.**

### Onde o ganho costuma estar (ordem prática)

Na prática do desafio, a ordem de impacto costuma ser:

1. **App:** `COPY` (de preferência binário) em vez de `INSERT` linha a linha
2. **Schema na carga:** sem índices pesados (UNIQUE/PK) durante o `COPY`; recriar depois
3. **UNLOGGED** vs LOGGED (se puder perder/refazer)
4. **Paralelismo** (workers/conexões) calibrado à máquina — não “quanto mais melhor”
5. **`shared_buffers`** e, se LOGGED, knobs de WAL/checkpoint
6. **`synchronous_commit=off`** (muitas vezes ganho pequeno neste desenho)

---

## 6. Julgamento simples

Pergunte só isto:

1. **Se o Postgres morrer agora, posso perder essa tabela e recarregar do CSV?**
   - Sim → UNLOGGED ok
   - Não → LOGGED

2. **Se eu respondi “ok” ao usuário, posso mentir por ~0,5 s em caso de crash?**
   - Sim (ETL interno) → `synchronous_commit=off` ok
   - Não (pagamento/pedido) → deixe `on`

3. **Estou medindo carga LOGGED grande?**
   - Sim → aí `max_wal_size`, `checkpoint_timeout`, `shared_buffers` importam
   - Não (UNLOGGED) → foque em `shared_buffers` + app (COPY, workers, índices)

### Matriz rápida: técnica × quando usar

| Técnica | OK quando | Perigosa quando |
| --- | --- | --- |
| UNLOGGED | Staging, ETL reproduzível, benchmark | Única cópia do dado; precisa replicar |
| `SET LOGGED` no fim | Quer carga rápida e depois durabilidade | Esquece de rodar; janela de reescrita não cabe |
| `synchronous_commit=off` | Carga refazível / lab | Confirmou ao usuário; setting global com outros apps no mesmo Postgres |
| WAL/checkpoint altos | Bulk LOGGED em máquina dedicada | Disco pequeno; precisa recovery rápido após crash |
| Dropar índices na carga | Carga inicial controlada | Consumidores dependem das constraints no meio da carga |
| `fsync=off` | Nunca | Sempre |

---

## 7. O que colocar no compose (guia rápido)

### Mínimo útil (aprender sem se perder)

- `shared_buffers=1GB` ou `2GB` (se tiver RAM)

### Só se for testar LOGGED de verdade

- `max_wal_size` / `min_wal_size`
- `checkpoint_timeout`
- `checkpoint_completion_target`

### Só se aceitar risco de lab

- `synchronous_commit=off`

### Se for recriar índices no final

- `maintenance_work_mem`
- (opcional) `max_parallel_maintenance_workers`

O resto (`work_mem`, `effective_io_concurrency`) quase não mexe no seu `COPY`. Pode ignorar no começo.

---

## 8. Três composes de referência

Ajuste usuário/senha/DB/volume/schema ao seu projeto.  
Os valores de memória assumem máquina com RAM confortável (ex.: ≥8–16 GB). Em máquina apertada, baixe `shared_buffers` e `maintenance_work_mem`.

### 8.1 Lab — máximo de velocidade (descartável)

Foco: desafio / benchmark.  
Tabela no app/schema deve ser **UNLOGGED** (ou `ALTER ... SET UNLOGGED`).

```yaml
services:
  postgres:
    image: postgres:16
    container_name: dgo-lab-postgres
    environment:
      POSTGRES_USER: dgo
      POSTGRES_PASSWORD: dgo
      POSTGRES_DB: dgo
      POSTGRES_INITDB_ARGS: "--locale=C"
    ports:
      - "5432:5432"
    command:
      - "postgres"
      - "-c"
      - "shared_buffers=2GB"
      - "-c"
      - "synchronous_commit=off"
      # WAL knobs abaixo ajudam pouco com UNLOGGED puro;
      # úteis se você também cria índices ou testa LOGGED no mesmo container.
      - "-c"
      - "max_wal_size=8GB"
      - "-c"
      - "min_wal_size=2GB"
      - "-c"
      - "checkpoint_timeout=30min"
      - "-c"
      - "checkpoint_completion_target=0.9"
      - "-c"
      - "wal_buffers=128MB"
      - "-c"
      - "wal_compression=lz4"
      - "-c"
      - "maintenance_work_mem=1GB"
    volumes:
      - dgo-lab-pgdata:/var/lib/postgresql/data
      - ./internal/store/schema.sql:/docker-entrypoint-initdb.d/01-schema.sql:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U dgo -d dgo"]
      interval: 2s
      timeout: 3s
      retries: 15

volumes:
  dgo-lab-pgdata:
```

**Aceita perder:** tabela UNLOGGED no crash; últimos commits se `synchronous_commit=off`.  
**Não use** como fonte da verdade.

---

### 8.2 Prod — durável (WAL “de verdade”)

Foco: dados que precisam sobreviver a crash.  
Tabela **LOGGED**. Sem atalho de commit.

```yaml
services:
  postgres:
    image: postgres:16
    container_name: dgo-prod-postgres
    environment:
      POSTGRES_USER: dgo
      POSTGRES_PASSWORD: dgo
      POSTGRES_DB: dgo
      # Em produção real: secrets, não senha fixa no YAML.
    ports:
      - "5432:5432"
    command:
      - "postgres"
      - "-c"
      - "shared_buffers=2GB"
      - "-c"
      - "effective_cache_size=6GB"
      - "-c"
      - "max_wal_size=4GB"
      - "-c"
      - "min_wal_size=1GB"
      - "-c"
      - "checkpoint_timeout=15min"
      - "-c"
      - "checkpoint_completion_target=0.9"
      - "-c"
      - "wal_compression=lz4"
      - "-c"
      - "maintenance_work_mem=1GB"
      # synchronous_commit fica no padrão (on) — não desligar
      # fsync nunca off
    volumes:
      - dgo-prod-pgdata:/var/lib/postgresql/data
      - ./internal/store/schema.sql:/docker-entrypoint-initdb.d/01-schema.sql:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U dgo -d dgo"]
      interval: 5s
      timeout: 5s
      retries: 10

volumes:
  dgo-prod-pgdata:
```

**Schema típico:** `CREATE TABLE ...` **LOGGED** (padrão), com PK/UNIQUE conforme a regra de negócio.  
**Carga em massa ainda pode:** dropar índices → COPY → recriar índices (mais rápido que manter índice linha a linha).

---

### 8.3 Prod com foco em velocidade (durável, mas afiado)

Foco: produção que precisa ser rápida na carga, **sem** abrir mão do WAL da tabela.  
Tabela **LOGGED**. Aceita `synchronous_commit=off` **só** se a carga for refazível / janela controlada (ETL), não para confirmação ao usuário.

```yaml
services:
  postgres:
    image: postgres:16
    container_name: dgo-prod-fast-postgres
    environment:
      POSTGRES_USER: dgo
      POSTGRES_PASSWORD: dgo
      POSTGRES_DB: dgo
    ports:
      - "5432:5432"
    command:
      - "postgres"
      - "-c"
      - "shared_buffers=2GB"
      - "-c"
      - "effective_cache_size=6GB"
      - "-c"
      - "max_wal_size=8GB"
      - "-c"
      - "min_wal_size=2GB"
      - "-c"
      - "checkpoint_timeout=30min"
      - "-c"
      - "checkpoint_completion_target=0.9"
      - "-c"
      - "wal_buffers=64MB"
      - "-c"
      - "wal_compression=lz4"
      - "-c"
      - "maintenance_work_mem=2GB"
      - "-c"
      - "max_parallel_maintenance_workers=4"
      - "-c"
      - "synchronous_commit=off" # só se aceitar perder ~últimos commits num crash
    volumes:
      - dgo-prod-fast-pgdata:/var/lib/postgresql/data
      - ./internal/store/schema.sql:/docker-entrypoint-initdb.d/01-schema.sql:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U dgo -d dgo"]
      interval: 5s
      timeout: 5s
      retries: 10

volumes:
  dgo-prod-fast-pgdata:
```

**Padrão de carga recomendado neste perfil**

1. Tabela LOGGED (durável)
2. Remover índices pesados (PK/UNIQUE) antes do COPY, se a janela permitir
3. COPY (binário/paralelo no app)
4. Recriar índices com `maintenance_work_mem` alto
5. Só então liberar a tabela para o resto do sistema

**Diferença para o lab:** aqui a tabela **não some** num crash (porque é LOGGED).  
Você ainda pode perder os **últimos** commits se `synchronous_commit=off`.

### Comparativo dos três perfis

| | Lab (8.1) | Prod durável (8.2) | Prod rápido (8.3) |
| --- | --- | --- | --- |
| Tabela | UNLOGGED | LOGGED | LOGGED |
| `synchronous_commit` | off | on (padrão) | off (só se aceitar risco) |
| WAL/checkpoint | agressivo (pouco efeito se UNLOGGED) | moderado | agressivo |
| Objetivo | tempo mínimo no desafio | sobreviver a crash | carga rápida sem zerar tabela |
| Pode zerar tabela no crash? | sim | não | não |
| Pode perder últimos commits? | sim | não (com `on`) | sim (se `off`) |

---

## 9. Checklist mental antes de copiar um `-c`

Para cada linha, pergunte:

1. Isso acelera **COPY**, **índice**, **SELECT**, ou **commit**?
2. O ganho depende de tabela **LOGGED** ou **UNLOGGED**?
3. Se o processo/OS cair agora, o que eu perco?
4. Cabe na RAM/disco desta máquina?
5. É setting de **lab** ou quero isso **sempre** em produção?

Altere **uma variável por vez** quando for medir. Senão você não sabe o que ajudou.

---

## 10. Resumo

### Em 4 frases

1. **WAL** = diário de segurança das escritas.
2. **LOGGED** usa diário; **UNLOGGED** não (e pode zerar no crash).
3. **`command -c`** = afina memória/diário/checkpoint do servidor, **não** define a tabela.
4. Rápido e descartável (desafio) ≠ durável (produção); a escolha é consciente.

### Frase de ouro do desafio

> Se o CSV é a fonte e a tabela é descartável, UNLOGGED + COPY + poucos índices na carga é o caminho.  
> Se o banco é a fonte da verdade, pague o WAL (LOGGED) e meça de verdade — não copie o compose do lab para produção sem julgar.

---

## 11. COPY (carga em massa e formato binário)

Referência oficial: [PostgreSQL COPY — Binary Format](https://www.postgresql.org/docs/current/sql-copy.html).

### 11.1 O que é o COPY

`COPY` é o comando nativo de carga/descarregamento em massa do Postgres. Em vez de milhares de `INSERT` (uma ida e volta por linha), você abre um cano e despeja muitas linhas de uma vez.

No app Go do desafio:

```sql
COPY person (nome, data_nascimento, profissao, email) FROM STDIN (FORMAT binary)
```

| Parte | Significado |
| --- | --- |
| `COPY` | Bulk load |
| `person` / `persons` | Tabela destino |
| `(nome, ...)` | Colunas e ordem do stream (`id` fica de fora se tiver default/sequence) |
| `FROM STDIN` | Dados vêm **pela conexão** (o app envia), não de um arquivo no disco do servidor |
| `(FORMAT binary)` | Stream no formato `PGCOPY`, não CSV texto |

**`FROM STDIN` não é o padrão** — a origem tem que ser explícita (`'arquivo'`, `PROGRAM`, ou `STDIN`). O `pgx` `CopyFrom` usa o modo cliente → servidor; a SQL ainda precisa dizer `FROM STDIN`.

Fluxo mental:

```text
CSV (texto) no app
  → parse / valida (email, data, …)
  → monta bytes no formato PGCOPY (appendRow)
  → COPY ... FROM STDIN (FORMAT binary)
  → Postgres grava nas colunas
  → você confere com SELECT / COUNT (dado normal)
```

Validação de regra de negócio (formato de email, `DD/MM/YYYY`) é **no app, antes** de montar o binário. O Postgres valida tipos e constraints da tabela.

---

### 11.1a Texto vs binário — o que significa de verdade

“Binário” **não** é colocar `0101` no channel. No computador tudo já é bytes. A diferença é **como** esses bytes estão organizados no cano do `COPY`.

#### Dois jeitos de mandar a mesma pessoa

Dados: Maria, nasceu 25/12/1990, Engenheira, maria@x.com

**Jeito texto (`FORMAT csv`):** você manda letrinhas, como num bloco de notas:

```text
Maria,1990-12-25,Engenheira,maria@x.com
```

O Postgres lê e pensa: “isso é texto… onde está a vírgula?… `1990-12-25` é uma data? Deixa eu converter…”. Ele **trabalha para entender**.

**Jeito binário (`FORMAT binary`):** você manda no formato interno tipado que o Postgres já usa, tipo formulário com caixinhas fixas:

```text
[ esta linha tem 4 campos ]
[ campo 1 tem 5 bytes ][ M a r i a ]
[ campo 2 tem 4 bytes ][ número da data ]   ← já é int32, não a string "1990-12-25"
[ campo 3 ... ][ Engenheira ]
[ campo 4 ... ][ email ]
```

Não é a string `"0100110"` na tela. São **números e tamanhos empacotados**, não um CSV legível. O Postgres quase não interpreta texto — só encaixa nas colunas. **Por isso costuma ser mais rápido.**

#### Analogia

| | Texto | Binário |
| --- | --- | --- |
| Como enviar uma foto | Descrever: “mulher, cabelo preto…” | Mandar o **arquivo .jpg** |
| Quem monta a imagem | Quem recebe lê a descrição | Já vem pronta |
| Velocidade | Mais lento | Mais rápido |
| Fácil de ler humano? | Sim | Não (parece lixo sem decodificar) |

#### Por que o binário precisa de header?

Porque no `COPY` o Postgres precisa confirmar o que vem no cano. Você disse `FORMAT binary`; a **primeira coisa** do stream tem que ser a assinatura `PGCOPY...` — como `%PDF` no início de um PDF ou os bytes mágicos de um ZIP.

Sem esse header, o Postgres não confirma “ok, é PGCOPY binário” e rejeita (ou interpreta errado).

No **texto/CSV não existe** esse header: as linhas já são o conteúdo, estilo arquivo `.csv` normal.

#### Onde cada coisa vive

| Onde | Texto | Binário |
| --- | --- | --- |
| Channel (Read → Worker) | linhas CSV cruas | pode **continuar igual** |
| Pipe (Worker → Postgres) | CSV de novo | header + tuplas PGCOPY + trailer |
| Header `PGCOPY` | não | **obrigatório** |

#### Resumo em 3 frases

1. **Texto** = manda CSV legível; o banco parseia.
2. **Binário** = manda no layout tipado do Postgres; o banco grava mais direto.
3. **Header** = “placa” no início dizendo “daqui pra frente é PGCOPY binário” — só nesse modo.

O channel pode continuar com a linha CSV. O “binário” acontece na hora de **empacotar e mandar no pipe** (`appendRow` + header), não porque o channel vira “zeros e uns”.

---

### 11.2 Anatomia do stream binário

```text
[ HEADER 19 bytes ]
[ LINHA 1 ]
[ LINHA 2 ]
...
[ LINHA N ]
[ TRAILER 2 bytes = 0xFFFF ]
```

Cada **linha** (tupla):

```text
int16  = número de colunas (ex.: 4)
para cada coluna:
  int32 = tamanho do valor em bytes  (ou -1 = NULL)
  N bytes = o valor
```

- `text`: bytes UTF-8 do texto  
- `date`: `int32` = dias desde **2000-01-01** (não a string `"1990-12-25"`)  
- Ordem dos inteiros: **big-endian**

---

### 11.3 `pgCopyHeader` — cabeçalho obrigatório

É a **capa obrigatória** do stream quando usa `FORMAT binary`. Sem ele, o binário não é aceito. (Com `FORMAT text`/CSV esse header **não** existe.)

```go
// Assinatura PGCOPY + flags(0) + extensão(0).
var pgCopyHeader = append(
	[]byte("PGCOPY\n\xff\r\n\x00"), // 11 bytes — assinatura
	0, 0, 0, 0,                     // 4 bytes — flags = 0
	0, 0, 0, 0,                     // 4 bytes — extensão = 0
)
// total: 19 bytes
```

Layout:

```text
[ assinatura 11 bytes ][ flags 4 bytes ][ extensão 4 bytes ][ ...dados da extensão... ][ linhas... ]
```

Com flags e extensão **zerados**, o header tem só os **19 bytes fixos**, sem “apêndice”. Depois vêm as linhas; no fim, o trailer `0xFFFF`.

**Resumo:** `pgCopyHeader` = capa obrigatória do COPY binário.

---

### 11.4 Flags e extensão no header

#### Flags (`int32`)

Máscara de bits: opções do arquivo/stream.

| Bit | Significado |
| --- | --- |
| bit 16 (`1 << 16`) | Inclui **OID** em cada linha (legado de tabelas `WITH OIDS`) |
| outros bits | **Reservados** — devem ser `0` |

Com `flags = 0` (caso do desafio):

- sem OID
- formato “normal” de tuplas: só nº de colunas + campos

Se ligasse o bit de OID, cada linha teria um campo a mais (o OID) antes das colunas — leitor e escritor teriam que combinar. Em Postgres moderno OIDs em tabela quase não se usam; **deixar 0 é o certo**.

**Analogia:** flags = interruptores no início do arquivo.  
Hoje só existe um interruptor documentado (OID), e você deixa tudo desligado.

#### Extensão (`int32` = tamanho em bytes)

Tamanho de uma **área opcional** logo após esses 8 bytes (flags + length).

```text
extensão = 0  → não tem bytes extras; a próxima coisa já é a 1ª linha
extensão = N  → vêm N bytes de “header extension”; o leitor deve pular/ignorar
```

Para que serve?

- Espaço reservado para o Postgres (ou ferramentas) no **futuro** colocarem metadados no header
- Hoje, na prática, **quase nunca tem nada útil** — a docs diz para tratar como “pule N bytes”
- Quem escreve o stream (você) manda `0` e não coloca bytes extras

**Analogia:** “tamanho do anexo do cabeçalho”.  
`0` = sem anexo.  
Se um dia viesse `8`, você leria/pulava 8 bytes antes da primeira linha.

#### Por que o código faz `0,0,0,0` duas vezes

```go
0, 0, 0, 0,  // flags = 0  (big-endian: 00 00 00 00)
0, 0, 0, 0,  // extensão = 0
```

É o `int32` `0` em **big-endian** (byte mais significativo primeiro), a ordem do formato binário do COPY.

Equivale a:

```go
binary.BigEndian.AppendUint32(nil, 0) // flags
binary.BigEndian.AppendUint32(nil, 0) // header extension length
```

Só que escrito na mão como literais.

#### O que lembrar na prática

| Campo | Valor no desafio | Se errar |
| --- | --- | --- |
| flags | `0` | Postgres pode rejeitar ou interpretar OID onde não tem |
| extensão | `0` | Se mentir o tamanho, desalinha o stream e as linhas “quebram” |

Para carga normal de `nome` / `date` / `text` / `email`: os dois são **sempre zero**.  
Você **não** “configura flags de performance” aqui — não tem relação com WAL, workers, etc.

**Uma frase cada:**

- **Flags:** opções do formato (hoje quase só “tem OID?”); use `0`.
- **Extensão:** quantos bytes extras de header vêm a seguir; use `0` e não mande extras.

O resto do stream (linhas + trailer `0xFFFF`) é que carrega os dados de verdade.

---

### 11.5 `flushBytes` — lote do envio pelo pipe

```go
// flushBytes: quando o buffer binário atinge esse tamanho, é enviado ao Pipe.
const flushBytes = 256 << 10 // 256 KB
```

É o **limite do buffer de envio** no pipe do COPY (não é regra do Postgres; é otimização do app):

1. Você vai montando linhas binárias no `buf`
2. Quando `len(buf) >= flushBytes` (~256 KB) → `pw.Write(buf)` manda esse pedaço
3. Depois `buf = buf[:0]` e continua

É o **“lote do envio pelo cano”**, não o lote do channel (`[][]byte` / 5000 linhas).

| Lote | Onde | O que é |
| --- | --- | --- |
| Lote do channel | Read → Worker | várias linhas CSV |
| `flushBytes` | Worker → Postgres (pipe) | pedaço do stream PGCOPY |

O **COPY continua um só**; só o stream é mandado em pedaços (menos writes pequenas).

**Resumo:** `flushBytes` = “quando o pacote de bytes do COPY enche, empurra no pipe”.

---

### 11.6 `appendRow` — uma linha no formato do Postgres

```go
func appendRow(b []byte, nome, prof, email []byte, days int32) []byte {
	b = binary.BigEndian.AppendUint16(b, 4) // 4 colunas
	b = binary.BigEndian.AppendUint32(b, uint32(len(nome)))
	b = append(b, nome...)
	b = binary.BigEndian.AppendUint32(b, 4) // date = 4 bytes
	b = binary.BigEndian.AppendUint32(b, uint32(days))
	b = binary.BigEndian.AppendUint32(b, uint32(len(prof)))
	b = append(b, prof...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(email)))
	b = append(b, email...)
	return b
}
```

Monta **uma tupla** no layout da seção 11.2. Campos como `[]byte` evitam `string` no caminho quente; `days` já é o `int32` da época do Postgres.

---

### 11.7 Resumo rápido do COPY

| Peça | Função |
| --- | --- |
| `COPY ... FROM STDIN (FORMAT binary)` | Abre o cano; app manda PGCOPY |
| `pgCopyHeader` | Capa obrigatória (19 bytes com flags/extensão 0) |
| flags / extensão | Sempre `0` neste desafio |
| `appendRow` | Uma linha tipada no stream |
| `flushBytes` | Empurra pedaços ~256 KB no pipe |
| trailer `0xFFFF` | Fim do stream |
| Validação (email/data) | No app, **antes** do binário |
