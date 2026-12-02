package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"d-go-5m/internal/store/store"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	nWorkers    = 24
	tamanhoLote = 10000
	dsnPadrao   = "postgres://dgo:dgo@localhost:5432/dgo?sslmode=disable"
)

type Register struct {
	nome            string
	data_nascimento string
	profissao       string
	email           string
}

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func main() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = dsnPadrao
	}

	f, err := os.Open("data.csv")
	if err != nil {
		panic(err)
	}
	defer f.Close()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		panic(err)
	}
	defer db.Close()
	fmt.Println("O banco de dados foi aberto com sucesso")

	// cada worker usa uma conexão por vez, então o pool precisa de pelo menos nWorkers
	db.SetMaxOpenConns(nWorkers)
	db.SetMaxIdleConns(nWorkers)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		panic(err)
	}

	r := make(chan Register, 1000)
	go func() {
		defer close(r) // único produtor: quem envia fecha o canal
		fmt.Println("O arquivo CSV foi lido com sucesso")
		read(ctx, bufio.NewReaderSize(f, 64*1024), r)
	}()

	var inseridos, ignorados atomic.Int64
	var falhou atomic.Bool
	var wg sync.WaitGroup
	wg.Add(nWorkers)
	for i := 0; i < nWorkers; i++ {
		go func() {
			defer wg.Done()
			ins, ign, err := writeWorker(ctx, db, r)
			inseridos.Add(ins)
			ignorados.Add(ign)
			if err != nil && !errors.Is(err, context.Canceled) {
				fmt.Println("erro no worker:", err)
				falhou.Store(true)
				cancel() // para o leitor e os outros workers
			}
		}()
	}

	wg.Wait()
	fmt.Printf("inseridos: %d | ignorados: %d\n", inseridos.Load(), ignorados.Load())
	if falhou.Load() {
		os.Exit(1)
	}
}

// writeWorker consome o canal e grava em lotes, cada lote em uma transação.
// Retorna quantos registros foram confirmados (commit) como inseridos e ignorados.
func writeWorker(ctx context.Context, db *sql.DB, r <-chan Register) (int64, int64, error) {
	queries := store.New(db)

	var tx *sql.Tx
	var q *store.Queries
	var inseridos, ignorados int64     // total já commitado
	var loteIns, loteIgn, noLote int64 // contadores do lote atual

	begin := func() error {
		t, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		tx, q = t, queries.WithTx(t)
		loteIns, loteIgn, noLote = 0, 0, 0
		return nil
	}
	commit := func() error {
		if err := tx.Commit(); err != nil {
			return err
		}
		inseridos += loteIns
		ignorados += loteIgn
		return nil
	}

	if err := begin(); err != nil {
		return 0, 0, err
	}

	for v := range r {
		nasc, errData := time.Parse("02/01/2006", v.data_nascimento)
		if errData != nil {
			loteIgn++ // data inválida: nem chega ao banco
			continue
		}

		n, errInsert := q.CreatePerson(ctx, store.CreatePersonParams{
			Nome:           v.nome,
			DataNascimento: nasc,
			Profissao:      v.profissao,
			Email:          v.email,
		})
		if errInsert != nil {
			// no Postgres, um erro aborta a transação inteira: desfaz o lote
			tx.Rollback()
			return inseridos, ignorados, errInsert
		}
		if n == 1 {
			loteIns++
		} else {
			loteIgn++ // e-mail já existia (ON CONFLICT DO NOTHING)
		}

		noLote++
		if noLote == tamanhoLote {
			if err := commit(); err != nil {
				return inseridos, ignorados, err
			}
			if err := begin(); err != nil {
				return inseridos, ignorados, err
			}
		}
	}

	if err := commit(); err != nil {
		return inseridos, ignorados, err
	}
	return inseridos, ignorados, nil
}

func read(ctx context.Context, buffer *bufio.Reader, ch chan<- Register) {
	readerCSV := csv.NewReader(buffer)

	if _, err := readerCSV.Read(); err != nil { // cabeçalho (com o BOM)
		fmt.Println("Erro ao ler o cabeçalho:", err)
		return
	}

	for {
		col, err := readerCSV.Read()
		if err == io.EOF {
			return
		}
		if err != nil {
			fmt.Println("Erro ao ler linha do csv:", err)
			return
		}

		if !emailRe.MatchString(col[3]) {
			fmt.Println("email invalido:", col[3])
		}

		select {
		case ch <- Register{
			nome:            col[0],
			data_nascimento: col[1],
			profissao:       col[2],
			email:           col[3],
		}:
		case <-ctx.Done(): // alguém falhou: para de ler
			return
		}
	}
}

// Comece com 64 KB (64 * 1024): É o tamanho ideal para quase qualquer leitura de disco em Go
// Suba para 256 KB (256 * 1024): Escolha esse valor se o arquivo estiver em um SSD rápido
// Use 1 MB (1024 * 1024): só se for muito muito grande

// Melhorias possíveis (do que mais ajuda para o que ajuda menos):
//
// 1. Reduzir round-trips: hoje cada linha é um INSERT separado e espera a resposta.
//    Enviar 1.000–5.000 linhas por comando (INSERT ... SELECT FROM UNNEST($1::text[], ...)
//    ou pgx.Batch) é a maior melhoria. Mantém o ON CONFLICT DO NOTHING.
//
// 2. COPY (pgx CopyFrom ou :copyfrom no sqlc): é o modo nativo de carga em massa do Postgres.
//    Não aceita ON CONFLICT, então é preciso garantir que não há e-mails repetidos
//    (carga em tabela temporária + INSERT ... ON CONFLICT DO NOTHING, ou TRUNCATE antes).
//
// 3. Criar o índice UNIQUE de email depois da carga: inserir com índice é mais lento.
//    Sem o índice, o ON CONFLICT não funciona, então isso combina com a opção 2.
//
// 4. Mais workers (testar 16, 24 e 32): ajuda enquanto o Postgres tem CPU livre.
//    Lembre de subir SetMaxOpenConns e SetMaxIdleConns junto com nWorkers.
//
// 5. Lote maior (50.000–100.000): quase não ajuda, só reduz COMMITs. Lote grande
//    também segura a transação por mais tempo e usa mais memória.
//
// 6. synchronous_commit = off (por transação, com SET LOCAL): acelera os COMMITs.
//    Em queda do servidor, os últimos commits podem ser perdidos, mas o banco não corrompe.
//
// 7. Log de progresso: imprimir a cada 500.000 linhas, com a taxa (linhas/s) e o tempo
//    decorrido. Assim dá para saber se o programa está andando.
//
// 8. Mais buffer no canal r (hoje 1000): só ajuda se o leitor de CSV ficar esperando
//    os workers com frequência. Meça antes de mexer.
//
// 9. Gravar o CSV já com as datas em ISO (YYYY-MM-DD): evita o time.Parse por linha.
