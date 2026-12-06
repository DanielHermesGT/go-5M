# Riscos das escolhas e alternativas

Documento de estudo. Para cada escolha do `dgo2`, mostra o que pode dar errado e o que dá para fazer no lugar. Não está tudo aplicado: a coluna "Aplicado" diz o que está no código hoje.

Onde estão as escolhas, em resumo:

- **Banco:** tabela `UNLOGGED`, sem chave primária, sem `UNIQUE` no e-mail, `synchronous_commit = off`, `COPY` como único modo de gravação.
- **Reader:** uma goroutine lê o CSV, faz o parse de cada linha em Go e monta lotes de 5.000 registros.
- **Writer:** 12 workers, cada um com um `COPY` por lote, com `pgx.CopyFromSlice`. Os erros são descartados.

---

## 1. Banco

### 1.1 Tabela `UNLOGGED` (Aplicado)

**Risco.** A tabela não escreve no WAL. Se o PostgreSQL cair de forma abrupta (queda de energia, `kill -9`, travamento), ele esvazia a tabela na recuperação e o resultado da carga some sem aviso. Também não é replicada: um standby não recebe os dados, e um `pg_basebackup` não copia o conteúdo.

**Alternativas.**

- **Tabela `LOGGED` desde o início.** Não há risco de perder a carga, mas cada linha passa a gerar WAL. Vale medir a diferença antes de decidir, porque com `synchronous_commit = off` o custo pode ser menor do que parece.
- **Carregar em `UNLOGGED` e depois `ALTER TABLE persons SET LOGGED`.** Mantém a carga rápida e devolve a durabilidade no fim. O `SET LOGGED` reescreve a tabela inteira com WAL, então o custo é pago depois, em uma etapa só.

### 1.2 Sem chave primária (Aplicado)

**Risco.**

- Nenhuma linha é única. Qualquer `UPDATE` ou `DELETE` por chave não tem como apontar para uma linha específica.
- Replicação lógica falha em `UPDATE` e `DELETE` sem chave (é preciso `REPLICA IDENTITY FULL`, que é caro).
- Buscas por `id` ou por e-mail fazem leitura sequencial de 5 milhões de linhas se não houver índice.

**Alternativas.**

- **Criar a PK depois da carga**, com `ALTER TABLE ... ADD PRIMARY KEY`. O índice é montado de uma vez, numa ordenação só, em vez de ser atualizado a cada `INSERT`. Foi a proposta do item 1 do `final_ajustes`, descartada pelo usuário, mas continua válida se a tabela precisar de chave no fim.
- **Índice não único em `email`, criado depois da carga** (`CREATE INDEX ON persons (email)`). Dá busca rápida por e-mail sem impedir repetidos.

### 1.3 Sem `UNIQUE` no e-mail (Aplicado)

**Risco.** E-mails repetidos entram na tabela. Se a regra do negócio for "um e-mail por pessoa", o banco não protege contra isso, e a limpeza fica para depois.

**Alternativas.**

- **Carregar numa tabela de staging e deduplicar no servidor**: `INSERT INTO persons SELECT ... FROM staging ON CONFLICT (email) DO NOTHING`. Mantém a regra, mas exige a tabela de staging e uma segunda gravação. Já foi medido: o `unnest` com `ON CONFLICT` levou de 16 a 22 s com o `UNIQUE`.
- **`UNIQUE` criado depois da carga.** Se houver repetidos, a criação do índice falha e mostra quais são. Precisa de um passo de deduplicação antes.
- **Deduplicar no reader** com um conjunto de e-mails vistos. Custa memória (5 milhões de strings) e é feito numa goroutine só.

### 1.4 `synchronous_commit = off` (Aplicado)

**Risco.** Se o servidor cair, os últimos commits podem ser perdidos: até cerca de três vezes o `wal_writer_delay` (uns 600 ms). O banco não corrompe, mas a carga pode ficar incompleta sem que ninguém perceba. Não confundir com `fsync = off`, que pode corromper o banco.

**Alternativa.** Deixar `synchronous_commit = on`. Como há um `COPY` por lote (cerca de 1.000 commits no total), o custo de `fsync` pode ser pequeno. Vale medir, porque o ganho desta opção é menor do que o das outras.

### 1.5 `COPY` como único modo de gravação (Aplicado)

**Risco.** Um erro no `COPY` (linha com número de campos errado, data inválida no formato do banco, e-mail que não cabe no tipo) derruba o lote inteiro, com até 5.000 linhas. Como o erro é descartado, ninguém vê. Ver o item 3.1.

**Alternativas.**

- **`INSERT ... SELECT FROM unnest(...)`.** Aceita `ON CONFLICT`, mas é mais lento (medido).
- **`COPY` em lotes menores**, para que um erro custe menos linhas. Aumenta o número de comandos e o tempo de ida e volta.
- **`COPY` com tratamento de erro por linha.** O PostgreSQL 17 tem `ON_ERROR ignore` para `COPY`, mas não está disponível no 16 usado no projeto.

### 1.6 Configuração do servidor (não aplicada)

**Risco.** O container usa os padrões do PostgreSQL: `shared_buffers` de 128 MB e `max_wal_size` de 1 GB. Uma tabela de cerca de 1 GB não cabe no buffer, e os checkpoints disparam durante a carga. Os padrões dão uma carga mais lenta e com variação grande entre execuções.

**Alternativas.** Ajustar via `command: postgres -c ...` no `docker-compose.yml`: `shared_buffers`, `max_wal_size`, `checkpoint_timeout` e `maintenance_work_mem`. Medir antes e depois, porque o efeito depende da máquina.

### 1.7 Schema só pelo Docker (Aplicado)

**Risco.** O `schema.sql` roda só na primeira subida, com volume vazio. Se o schema mudar, o banco antigo fica com a definição velha sem aviso, e o programa continua funcionando com ela. Isso já aconteceu neste projeto, com o `UNIQUE`.

**Alternativa.** Migrações versionadas (por exemplo `golang-migrate` ou um script que roda antes do programa e confere a versão).

### 1.8 Credencial fixa no código (Aplicado)

**Risco.** O DSN, com usuário e senha, está em uma constante no `main.go`. Em uso local é aceitável, mas o código não pode ir para um repositório público com essa senha.

**Alternativa.** Ler o DSN de uma variável de ambiente (`os.Getenv("DATABASE_URL")`). Foi o que o programa fazia antes da simplificação.

---

## 2. Reader

### 2.1 Parse de cada linha em Go (Aplicado)

**Risco principal: linha com dados que o parser não aceita é descartada sem aviso.** Hoje o parser rejeita aspas e vírgulas dentro de campos. Um CSV real com `"Silva, João"` ou com aspas perde essas linhas em silêncio, e a contagem final fica menor que o arquivo. Esse é o risco mais grave do projeto, porque a carga parece bem-sucedida.

**Alternativas.**

- **`encoding/csv`.** Trata aspas corretamente. É mais lento: aloca uma string por campo e copia os bytes duas vezes (mais detalhes em `Read.md`).
- **`FORMAT csv` no `COPY`**, enviando as linhas cruas e deixando o PostgreSQL fazer o parse. Foi medido: ficou mais lento (4,2 s contra 3,4 s), porque o servidor já está no limite de CPU.
- **Contar as linhas rejeitadas** e imprimir o total no fim. Não muda a velocidade e deixa o problema visível.

### 2.2 Uma goroutine para o reader

**Risco.** Se os workers ficarem mais rápidos que a leitura, o reader vira o gargalo. Hoje a leitura leva cerca de 1,1 s, bem abaixo do total, mas um CSV maior ou um disco mais lento muda isso.

**Alternativa.** Dividir o arquivo em faixas por tamanho, ajustando cada início para a próxima quebra de linha, e ler as faixas em paralelo. O custo é a complexidade a mais no código.

### 2.3 Descarte de cabeçalho e BOM (Aplicado)

**Risco.** O cabeçalho é descartado sem conferir o conteúdo. Um arquivo sem cabeçalho perde a primeira linha em silêncio. O BOM só é tratado em UTF-8. Um CSV com `;` como separador não é lido (todas as linhas viram erro e são descartadas).

**Alternativas.** Conferir se a primeira linha é o cabeçalho esperado antes de descartá-la. Aceitar o separador como parâmetro.

### 2.4 Erro de leitura encerra a leitura sem aviso (Aplicado)

**Risco.** Se o disco falhar no meio do arquivo, o reader para e o programa termina como se tivesse carregado tudo. A tabela fica parcial e o tempo é impresso normalmente.

**Alternativa.** Propagar o erro: o reader devolve o erro por um canal, e o `main` sai com código diferente de zero.

### 2.5 Leitura com `bufio` de 1 MB (Aplicado)

**Risco.** Não há risco relevante. O buffer só afeta a quantidade de chamadas ao sistema.

**Alternativa.** `mmap` do arquivo. Pode ser um pouco mais rápido, mas complica o código e o tratamento de erros. Não vale a pena antes de o reader ser o gargalo.

---

## 3. Writer

### 3.1 Erros descartados (Aplicado)

**Risco.** Este é o outro risco grave. Se um `COPY` falhar, o lote de até 5.000 linhas some sem registro. Combinado com o descarte de linhas inválidas do reader, a única forma de saber que algo deu errado é contar as linhas na tabela no fim.

**Alternativas.**

- **Registrar cada erro** com o número do lote e a mensagem, e imprimir o total de lotes com erro no fim.
- **Parar no primeiro erro** (cancelar o contexto e sair com código 1). Custa a carga inteira, mas nada some em silêncio.
- **Tentar o lote de novo** uma vez antes de desistir, para erros temporários de conexão.

### 3.2 Um worker sem conexão para em silêncio (Aplicado)

**Risco.** Se `pool.Acquire` falhar, o worker sai sem avisar. Se todos falharem, ninguém lê o channel, o reader trava no envio, e o `wg.Wait()` retorna. O programa imprime o tempo e sai como se estivesse tudo certo, com a tabela vazia ou parcial.

**Alternativa.** Contar os workers que saíram com erro, ou cancelar o contexto e propagar o erro para o `main`.

### 3.3 `pgx.CopyFromSlice` aloca um `[]any` por linha (Aplicado)

**Risco.** São 5 milhões de slices pequenos na heap, que o coletor de lixo precisa limpar. O custo é de dezenas de milissegundos, não segundos, porque a carga é limitada pelo PostgreSQL.

**Alternativa.** Um `pgx.CopyFromSource` próprio, que reutiliza um array `[4]any` por worker. Já foi escrito e revertido para manter o código pequeno, porque a diferença não justificou a complexidade.

### 3.4 12 workers fixos (Aplicado)

**Risco.** Os 12 workers disputam a CPU com os 12 processos do PostgreSQL, que rodam na mesma máquina. O número ideal depende da máquina e da carga do servidor.

**Alternativas.** Medir 6, 8 e 12 workers, cada um com o mesmo protocolo de medição. Em produção, o número de workers fica ligado ao tamanho do pool e ao tamanho do banco, não ao número de threads da máquina.

### 3.5 Sem cancelamento por contexto (Aplicado)

**Risco.** O `ctx` é `context.Background()`, então não há como parar a carga de forma limpa. Um `Ctrl+C` mata o processo no meio de um `COPY`, e o último lote pode ficar pela metade no cliente (o servidor descarta, porque o `COPY` não foi concluído).

**Alternativa.** Usar `signal.NotifyContext` para cancelar o contexto no `Ctrl+C` e deixar o `COPY` terminar ou falhar de forma controlada.

### 3.6 Pool com `MaxConns` igual ao número de workers (Aplicado)

**Risco.** Não há folga. Uma conexão presa (por exemplo, esperando um lock) para um worker inteiro. Também não há como abrir uma conexão extra para uma consulta de conferência enquanto a carga roda.

**Alternativa.** Um pool com folga (`MaxConns = nW + 2`), se for preciso conferir a tabela durante a carga.

---

## 4. Resumo

| Escolha | Risco principal | Alternativa mais útil |
| :--- | :--- | :--- |
| `UNLOGGED` | Tabela some numa queda | `LOGGED`, ou `SET LOGGED` no fim |
| Sem PK | Sem chave para atualizar ou replicar | Criar a PK depois da carga |
| Sem `UNIQUE` | Repetidos entram | Staging com `ON CONFLICT`, ou `UNIQUE` depois |
| `synchronous_commit = off` | Perda dos últimos commits numa queda | Medir com `on` |
| `COPY` único | Um erro perde um lote inteiro | Lotes menores e registro de erros |
| Parse no Go | Linhas com aspas são descartadas em silêncio | Contar as rejeitadas, ou `encoding/csv` |
| Erros descartados | Carga parcial sem aviso | Registrar erros e sair com código 1 |
| `CopyFromSlice` | Um `[]any` por linha | `CopyFromSource` próprio |
| 12 workers | Disputa com o PostgreSQL | Medir 6 e 8 |
