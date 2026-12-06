# IO e Paralelismo em Go (5M de registros)

Documento de estudo do projeto `go/5M/dgo2`. Cada tópico é adicionado em uma seção própria.

---

## 1. Núcleos, threads e processador

### O que é um núcleo (core)

Núcleo é a parte do processador que executa as instruções dos programas. Pense nele como um funcionário: pega uma tarefa, executa e depois pega a próxima. Um processador com vários núcleos é uma equipe em que vários funcionários trabalham ao mesmo tempo.

### O que é uma thread

Thread (no sentido de hardware) é uma fila de tarefas que um núcleo consegue acompanhar. Alguns núcleos conseguem tocar duas filas: quando uma tarefa fica parada esperando algo, como dados da memória, o núcleo adianta a outra. A Intel chama isso de **Hyper-Threading**.

Analogia: um cozinheiro com duas panelas no fogão. Enquanto uma água ferve, ele mexe a outra. Ele continua sendo uma pessoa só, então duas panelas não dobram o trabalho, mas ele perde menos tempo esperando.

### Processador híbrido (caso do i7-1355U)

O processador usado neste projeto é um **Intel Core i7-1355U**, que tem dois tipos de núcleo:

| Tipo | Quantidade | Threads por núcleo | Total de threads |
| :--- | :---: | :---: | :---: |
| **P-cores** (performance, rápidos) | 2 | 2 | 4 |
| **E-cores** (eficiência, mais lentos e econômicos) | 8 | 1 | 8 |
| **Total** | **10** | | **12** |

Por isso o sistema mostra 12 CPUs, mesmo com 10 núcleos físicos.

No `lscpu`, a linha `Thread(s) per core: 2` é um valor máximo, válido só para os P-cores. Por isso, multiplicar `Core(s) per socket` (10) por `Thread(s) per core` (2) dá 20, mas o total real é 12.

### Como o sistema e o Go enxergam

- `nproc` retorna `12`: é o número de threads que o sistema operacional consegue agendar.
- `runtime.NumCPU()` em Go também retorna `12`.
- Até 12 tarefas podem rodar ao mesmo tempo. As duas threads de um P-core dividem o mesmo núcleo, então não são tão rápidas quanto dois núcleos separados.

### Comandos para verificar

```bash
nproc                                          # total de threads visíveis (12)
lscpu | grep -E "^(CPU\(s\)|Core|Thread)"      # detalhes do processador
```

### Resumo

- **Núcleo**: unidade que executa instruções.
- **Thread**: fila de tarefas que um núcleo consegue acompanhar.
- **CPU lógica**: o que o sistema operacional e o Go contam (aqui, 12).
- No i7-1355U: 10 núcleos físicos (2 P-cores com 2 threads cada + 8 E-cores com 1 thread cada) = 12 threads.

---

## 2. Goroutines, núcleos e threads

### Analogia: a cozinha de um restaurante

Imagine uma cozinha:

- **Cozinheiros** = os **12 núcleos/threads** do seu PC. Só eles cozinham de verdade. Não existem mais do que 12 cozinheiros.
- **Pedidos na comanda** = as **goroutines**. Cada pedido é uma tarefa a ser feita. Você pode ter 10.000 pedidos na mesma hora.
- **O gerente da cozinha** = o **Go**. Ele pega um pedido e entrega para um cozinheiro livre.

A regra é: **muitos pedidos, poucos cozinheiros**. Os 10.000 pedidos existem, mas só 12 estão sendo cozinhados ao mesmo tempo. O resto espera na fila.

### E quando um pedido fica parado?

Se um pedido precisa esperar o forno (ou seja, esperar algo, como um dado chegar), o cozinheiro **não fica parado esperando**. O gerente tira esse pedido dele e entrega outro pedido que está pronto para ser feito.

É por isso que o Go consegue ter muitas goroutines sem desperdiçar os cozinheiros: as que estão esperando não ocupam ninguém.

### Aplicando no seu projeto

- **`Read`** é um pedido que nunca para de cortar legumes (ler CSV e converter datas). Ele ocupa um cozinheiro o tempo todo.
- **Os 10 `Writer`s** são pedidos que ficam esperando comida chegar no balcão (o `channel`). Enquanto o balcão está vazio, eles não ocupam cozinheiro nenhum. Quando chega comida, aí sim eles trabalham.

### Em código

```go
for i := 0; i < 10000; i++ {
    go fazAlgo()
}
```

Isso cria 10.000 goroutines (pedidos). O Go vai rodar no máximo 12 ao mesmo tempo, porque o seu PC tem 12 threads.

---

## 3. Modelo G, M e P (runtime do Go)

### Resumo

Goroutine não é thread, nem núcleo. É uma tarefa leve que o Go agenda sozinho. O sistema operacional só enxerga as threads reais, e são elas que rodam nos núcleos.

São três camadas:

| Sigla | Nome | O que é | Quem gerencia |
| :--- | :--- | :--- | :--- |
| **G** | Goroutine | Uma função rodando de forma concorrente, com pilha inicial de ~2 KB | Runtime do Go |
| **M** | Machine (thread) | Uma thread real do Linux | Kernel do Linux |
| **P** | Processor lógico | Uma "permissão" para executar código Go. Só quem tem um P roda Go | Runtime do Go |

No seu PC, o número de **P** é igual ao de CPUs lógicas: `GOMAXPROCS = 12`. Ele pode ser verificado com `runtime.GOMAXPROCS(0)`.

### Como as camadas se encaixam

```mermaid
flowchart TB
    subgraph GO["Runtime do Go (espaço do usuário)"]
        G1["G: Read (lê CSV)"]
        G2["G: Writer 1"]
        G3["G: Writer 2"]
        G4["G: ... (10 writers)"]
        G5["G: main (espera o wg)"]
        P1["P1 (12 permissões)"]
        P2["P2"]
        P12["P12"]
    end
    subgraph OS["Kernel Linux"]
        M1["M1 (thread)"]
        M2["M2 (thread)"]
        M3["M3 (thread)"]
    end
    subgraph CPU["i7-1355U (12 threads de hardware)"]
        H["Threads de hardware"]
    end
    G1 --> P1
    G2 --> P2
    P1 --> M1
    P2 --> M2
    M1 --> H
    M2 --> H
    M3 --> H
```

O fluxo é este:

1. Uma goroutine (G) só executa código Go quando recebe um P livre.
2. Esse P é ligado a uma thread M, que o kernel põe para rodar em uma thread de hardware do processador.
3. O kernel decide em qual núcleo (P-core ou E-core) a thread roda. O Go não controla isso.

### Três regras que resolvem a maioria das dúvidas

1. **Quantidade de goroutines não é limitada pelo número de núcleos.** Você pode criar 10.000 goroutines. Só até 12 delas (um por P) rodam ao mesmo tempo. As outras ficam esperando na fila.

2. **Goroutine esperando não ocupa núcleo.** Quando uma goroutine espera algo, como um channel vazio, um `wg.Wait()` ou I/O, ela é "estacionada" e libera o P para outra goroutine. Por isso, mesmo com 10 writers, o núcleo fica livre enquanto eles esperam dados.

3. **Chamadas bloqueantes de sistema não travam as outras goroutines.** Quando uma goroutine faz uma leitura de arquivo que bloqueia no kernel, o runtime cria ou usa outra thread M para manter os demais P rodando.

### Aplicando ao seu código (dgo2)

- `Read` faz `csv.Reader` e `time.Parse` sem parar. É trabalho de CPU, então ocupa um P o tempo todo.
- Os 10 `Writer`s ficam bloqueados no `<-r` quando o channel está vazio. Enquanto esperam, não usam CPU. Eles só consomem núcleo quando chega trabalho.
- `main` fica parado no `wg.Wait()`.

Isso corrige uma suposição que fiz antes, de que os 11 workers ocupariam 11 threads o tempo todo. Na prática, eles ocupam CPU só quando há dados para processar. Se o `Read` for mais lento que os workers, eles vão ficar quase sempre parados no channel.

---

## 4. Channel, disputa de lock e custo de envio

A ideia central é esta: um channel tem uma única fila de acesso. Se muitas goroutines disputam essa fila para cada item pequeno, o tempo gasto na disputa pode ser maior que o tempo de trabalho útil.

### A analogia do guichê

Imagine um guichê de banco com uma só janela:

- O channel é o guichê, e só uma pessoa é atendida por vez.
- Cada goroutine que quer enviar ou receber um item é uma pessoa na fila.
- Quem está na frente é atendido, e os outros esperam.

Se cada atendimento leva 5 minutos, a fila não importa muito. Se cada atendimento leva 1 segundo, a fila vira o gargalo. No channel acontece o mesmo: se a operação de enviar ou receber é mais demorada que o trabalho em cada item, a fila passa a dominar o tempo total.

### Os três custos

**1. Disputa pelo lock.** Cada `send` e cada `recv` trava o mesmo mutex interno do channel. Com muitas goroutines, elas se revezam nessa trava.

**2. Dados indo de um núcleo para outro.** A estrutura do channel fica em uma região da memória que o processador guarda em cache. Quando goroutines em núcleos diferentes mexem nela, o cache precisa ser atualizado entre os núcleos. É como uma mesa de trabalho compartilhada: cada um pega a mesa, mexe, e a deixa para o próximo.

**3. Esperar e acordar.** Quando uma goroutine não consegue enviar ou receber, ela é colocada em uma fila de espera e deixa de rodar. Depois, precisa ser acordada. Isso custa tempo do runtime. Vale notar que é uma troca de goroutine dentro do Go, que é mais barata que uma troca de contexto do sistema operacional. Ainda assim, o custo se soma quando acontece milhões de vezes.

### Quando isso vira problema

A conta que importa é comparar o custo do trabalho com o custo do envio:

- Se processar um item leva 1 µs e enviar pelo channel leva 0,1 µs, o envio é 10% do tempo. Vale a pena paralelizar o processamento.
- Se processar um item leva 50 ns e enviar leva 100 ns, o envio é o gargalo. Mais workers só disputam mais o mesmo lock.

Os números acima são só ilustrativos. O custo real depende da máquina e da carga, e precisa ser medido.

### A Lei de Amdahl, em palavras simples

Se uma parte do programa precisa acontecer em sequência (no seu caso, ler o CSV em uma goroutine só), essa parte fixa um limite máximo de melhoria. No exemplo:

- Leitura: 1 µs por linha, sempre sequencial.
- Processamento: 0,05 µs por linha, que pode ser paralelo.

Mesmo com paralelismo perfeito, o tempo mínimo é de 1 µs por linha. O ganho máximo é de cerca de 5%. Não importa quantos workers você coloque.

### O que isso significa para o seu código

- A leitura do `Read` é sequencial, então ela define o limite de velocidade.
- Cada linha gera um envio individual pelo channel. Com 5 milhões de linhas, os custos de envio se repetem 5 milhões de vezes. É por isso que os **lotes** podem ajudar: menos envios, menos disputa pelo lock.
- Como o `Writer` hoje só descarta os valores, ele faz trabalho quase nulo. Nesse caso, mais workers não tem efeito, e o gargalo é o `Read` e o próprio channel.

### Duas correções ao texto de referência

- **Goroutine esperando não é troca de contexto do sistema operacional.** O texto usa a expressão de forma genérica. Dentro do Go, a troca é mais leve, mas o custo existe.
- **O `ReuseRecord` só importa se você enviar a slice de `csv.Reader` para outra goroutine.** No seu código, o `Read` converte cada linha em um `model.Register` novo, com valores copiados. Então o problema descrito não se aplica diretamente ao seu caso.

### Como verificar na prática

Use o `Tempo total` que foi adicionado ao `main.go`:

1. Teste com `nW` em `1`, `2`, `4` e `10`.
2. Compare o tempo para ver se há ganho real ou se o tempo estabiliza ou piora.
3. Depois, compare com os lotes de 500, quando você decidir implementá-los.

Se o tempo não melhora com mais workers, isso confirma que o gargalo está na leitura ou no channel, e não no processamento.
