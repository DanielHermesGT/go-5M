# Leitura do CSV (5M de registros)

Documento de estudo do projeto `go/5M/dgo2`. Explica como a leitura funciona hoje e quais são as formas de otimizá-la.

As linhas citadas nas seções 2 e 3 se referem ao código **antes** das otimizações marcadas como "Sim" na tabela da seção 4. O resultado das mudanças está na seção 6.

---

## 1. Dados reais do arquivo

Verificação do `data.csv` em `go/5M/dgo2/cmd/server/`:

- **Tamanho:** 368 MB
- **Linhas:** 5.000.001 (1 cabeçalho + 5 milhões de registros)
- **Média:** cerca de 74 bytes por linha
- **Aspas:** 0 linhas com `"`, ou seja, nenhum campo entre aspas
- **BOM:** o arquivo começa com o BOM UTF-8 (`﻿nome,...`), que o código já trata

---

## 2. Como a leitura acontece hoje

1. **Abertura e buffer.** O `main` abre o arquivo e cria um `bufio.Reader` de 256 KB (`main.go`, linhas 30-31). O sistema entrega o arquivo em blocos, e o buffer guarda esses blocos.

2. **Remoção do BOM.** O `Read` espia os 3 primeiros bytes e descarta o BOM se ele existir (`read.go`, linhas 19-22).

3. **Parse do CSV.** `csv.NewReader` lê o buffer e separa os campos, tratando aspas e vírgulas. Para cada linha, ele copia os bytes dos campos para um buffer interno, converte esse buffer em uma única `string` (a linha inteira) e cria um `[]string` novo, cujos campos são pedaços dessa string. O `[]string` só é reaproveitado se `ReuseRecord` estiver ativo (não está).

4. **Cabeçalho.** A primeira linha é lida e descartada (`read.go`, linhas 25-31).

5. **Loop por linha.** Para cada linha:
   - `reader.Read()` faz o parse do CSV (linha 34);
   - `time.Parse` converte a data usando o layout `02/01/2006` (linha 43);
   - é montada uma `model.Register` (linhas 51-55);
   - ela é enviada ao channel (`r <- ...`).

6. **Consumo.** O `Writer` recebe e descarta os valores. Hoje ele não faz trabalho útil.

Tudo isso roda em **uma única goroutine**, então a leitura é sequencial do começo ao fim.

---

## 3. Onde o tempo provavelmente vai

Essas são hipóteses, e precisam ser medidas:

- **Alocação e parse do `encoding/csv`:** faz duas alocações por linha (a string da linha e o `[]string`), copia os bytes duas vezes e guarda a posição de cada campo, o que também pressiona o garbage collector.
- **`time.Parse`:** é genérico e interpreta o layout a cada linha.
- **Envio por linha no channel:** 5 milhões de operações de sincronização.
- **I/O do disco:** para 368 MB, costuma ser pequeno se o arquivo já estiver no cache do sistema, mas precisa ser medido.

---

## 4. Formas de otimizar

| Técnica | O que melhora | Ganho esperado | Cuidados | Aplicado |
| :--- | :--- | :--- | :--- | :---: |
| **Medir antes** (tempo por etapa, `pprof`, `time cat data.csv > /dev/null` como referência de I/O) | Mostra o gargalo real | Nenhum direto, mas evita otimizar a coisa errada | Fazer com arquivo "quente" e "frio" | Não |
| **Trocar `encoding/csv` por leitura de linha + split** (`bytes.IndexByte` para vírgulas) | Menos alocações e parse mais simples | Alto | Só vale enquanto não houver aspas. O arquivo atual não tem | Sim |
| **Parse de data manual** (`dd/mm/yyyy` tem tamanho fixo, então `time.Date` com dígitos) | Elimina o `time.Parse` genérico | Médio | Precisa tratar datas inválidas | Sim |
| **Lotes no channel** (ex.: 500 registros por envio) | 5 milhões de envios viram cerca de 10 mil | Médio a alto | Mudar tipo do channel e tratar o último lote | Sim |
| **Mover o parse para os workers** | Deixa o `Read` só com leitura de linhas | Depende de quantos workers | Ao guardar a linha, copiar os bytes: `bufio.Scanner.Bytes()` reutiliza o buffer | Não |
| **Leitura paralela do arquivo** (dividir em faixas, ajustar na quebra de linha, `io.SectionReader`) | Paraleliza a própria leitura | Alto, se o parse for o gargalo | Cabeçalho e BOM só na primeira faixa; mais complexo | Não |
| **Não imprimir por linha em erros** (`fmt.Printf` no loop de `read.go`, linha 46) | Evita I/O lento no terminal se houver muitas datas inválidas | Depende dos erros | Só relevante se houver muitos erros | Não |
| **Ajustar o buffer** (64 KB a 1 MB) | Menos chamadas de leitura | Pequeno | Testar, o ganho costuma ser baixo | Não |

---

## 5. Ordem sugerida

1. **Medir**, separando leitura de disco, parse e envio. Sem isso, qualquer otimização é um chute.
2. **Parse de data manual** e **trocar `encoding/csv`** por split, já que o arquivo não tem aspas. Costumam dar o maior ganho com menos mudanças.
3. **Lotes** no channel.
4. **Mover o parse para os workers**, se a CPU continuar sendo o gargalo.
5. **Leitura paralela do arquivo**, só se depois disso o `Read` ainda for o limite e o disco aguentar.

---

## 6. Resultado das mudanças aplicadas

Foram aplicadas três mudanças: split por vírgula no lugar do `encoding/csv`, parse de data manual e lotes de 500 registros no channel.

> Na etapa do banco (veja [writer.md](writer.md)), o lote passou de 500 para 5.000 registros (`BatchSize`), porque cada lote vira um comando no banco, e o channel passou a ter 24 lotes de capacidade. As medições desta seção são da versão com lotes de 500.

### O que mudou no código

- **`internal/utils/read.go`**: lê linha a linha com `ReadSlice('\n')` e envia lotes de até 500 registros (`batchSize`). O último lote, quase sempre menor, é enviado ao final.
- **`internal/utils/parse.go`** (novo): `parseLine` separa os 4 campos com `strings.IndexByte`, e `parseDate` converte `dd/MM/yyyy` com `time.Date`, validando dia e mês (o `time.Date` sozinho transformaria `31/02` em `03/03`).
- **`cmd/server/main.go` e `internal/utils/writer.go`**: o channel agora é `chan []model.Register`. A capacidade passou de 100.000 registros para 100 lotes (até 50 mil registros na fila).

### Comportamentos que mudaram

- **Aspas não são mais suportadas.** Uma linha com `"` é rejeitada com erro, em vez de ser interpretada errado. O arquivo atual não tem aspas.
- **Linha inválida não interrompe a leitura.** Linha com data inválida, número de campos errado ou aspas é impressa com o número da linha e ignorada. Antes, um erro do CSV interrompia a leitura.
- **Menos alocações por linha.** Os campos de texto do `Register` apontam para pedaços da mesma string da linha. O `encoding/csv` também gerava uma string por linha, mas criava ainda um `[]string` e copiava os bytes duas vezes. Agora são uma alocação e uma cópia.

### Medições

Mesma máquina, mesmo arquivo (`data.csv`, 5 milhões de registros), `nW = 1`, buffer de 1 MB, 3 execuções de cada:

| Versão | Tempo total |
| :--- | :--- |
| Antes (`encoding/csv` + `time.Parse` + 1 envio por linha) | 1,69 s a 1,79 s |
| Depois (split + parse manual + lotes de 500) | 1,13 s a 1,17 s |

Uma redução de cerca de 35%. A leitura continua sendo sequencial, em uma goroutine só, e o `Writer` ainda não faz trabalho útil.

### Testes

Em `internal/utils/`:

- `parse_test.go`: `parseDate` dá o mesmo resultado que `time.Parse` para todas as datas de 1900 a 2100, rejeita datas inválidas e trata ano bissexto; `parseLine` trata linha válida, poucos campos, campos demais, aspas e data inválida.
- `read_test.go`: BOM, quebra de linha `\r\n`, tamanho dos lotes (500, 500 e 203 para 1.203 linhas), última linha sem quebra de linha, linhas em branco e inválidas, arquivo só com cabeçalho.

Rodar com `go test ./...` a partir de `go/5M/dgo2`.

---

## 7. Por que ficou mais rápido

O ganho vem de várias economias pequenas por linha, que somadas em 5 milhões de linhas viram mais de meio segundo.

Em tempo por linha (tempo total ÷ 5 milhões):

- **Antes:** 1,74 s ÷ 5M ≈ 350 ns por linha
- **Depois:** 1,15 s ÷ 5M ≈ 230 ns por linha
- **Economia:** cerca de 120 ns por linha

Foi medido só o total antes e depois, não o quanto cada mudança contribuiu. O que segue explica por que cada uma deve ajudar, mas a divisão exata do ganho é uma hipótese até medir.

### 7.1 `encoding/csv` contra `parseLine`

O `encoding/csv` é feito para o caso geral: campos com aspas, aspas escapadas, comentários, contagem de campos. Para cada linha ele faz mais trabalho do que este arquivo precisa.

| Etapa | `encoding/csv` | `parseLine` |
| :--- | :--- | :--- |
| Lê a linha | `ReadSlice` | `ReadSlice` (igual) |
| Separa os campos | Percorre a linha tratando aspas e copia os bytes dos campos para um buffer interno (`recordBuffer`) | Procura as vírgulas com `strings.IndexByte` e não copia nada |
| Guarda posições | Registra índice e posição (linha e coluna) de cada campo | Não guarda |
| Monta o resultado | Converte o buffer em string (uma cópia dos bytes e uma alocação) e cria um `[]string` novo (outra alocação) | Converte a linha em string uma vez (uma alocação). O array dos 4 campos fica na pilha |

Resumindo: cada linha passa a ter **1 alocação em vez de 2** e **1 cópia dos bytes em vez de 2**, além de menos controle interno. Isso também reduz o trabalho do garbage collector.

Isso aparece no código-fonte do Go instalado, em `encoding/csv/reader.go`: o buffer interno (linha 360), `str := string(r.recordBuffer)` (linha 441) e o `make([]string, ...)` (linha 444).

### 7.2 `time.Parse` contra `parseDate`

O `time.Parse` é genérico. A cada chamada ele percorre o layout `"02/01/2006"` pedaço por pedaço, preparado para aceitar nomes de mês, fusos horários, frações de segundo e outros formatos.

O `parseDate` já sabe o formato. Ele confere se há `/` nas posições 2 e 5, converte os dígitos com uma conta simples e chama `time.Date` uma vez. A validação de dia e mês ainda custa um pouco, mas é bem menos que interpretar o layout.

### 7.3 Lotes no channel

Antes, cada linha fazia um envio. Cada envio trava o channel e, como o `Writer` é bem mais rápido que o `Read`, ele costuma estar parado esperando. Então cada envio ainda precisa **acordar** a goroutine que recebe, o que custa tempo do runtime.

Com lotes, são cerca de 10 mil envios e 10 mil despertares em vez de 5 milhões. Pelo que vimos na seção 4 do `IO.md`, esse tipo de custo por item é um dos maiores quando o trabalho por item é pequeno, então é provável que essa mudança tenha sido uma parte relevante do ganho.

### 7.4 Como saber o ganho de cada mudança

Para medir de verdade, há dois caminhos:

- rodar o `pprof` na versão nova (e numa versão antiga) e comparar quanto tempo vai para `csv.Read`, `time.Parse` e `chansend`;
- ou aplicar uma mudança por vez e medir o `Tempo total` a cada passo.
