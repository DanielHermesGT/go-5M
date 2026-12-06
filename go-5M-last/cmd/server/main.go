package main

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"go5m/internal/utils"

	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultDSN = "postgres://dgo:dgo@localhost:5432/dgo?sslmode=disable"

func main() {
	inicio := time.Now()
	ctx := context.Background()

	nW := 11 // threads de hardware desta máquina (runtime.NumCPU())

	cfg, err := pgxpool.ParseConfig(defaultDSN)
	if err != nil {
		panic(err)
	}
	cfg.MaxConns = int32(nW)
	cfg.MinConns = int32(nW) // conexões quentes
	cfg.ConnConfig.RuntimeParams["synchronous_commit"] = "off"

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		panic(err)
	}
	defer pool.Close()

	f, err := os.Open("data.csv")
	if err != nil {
		panic(err)
	}
	defer f.Close()

	// Capacidade em lotes: ~2 por worker (folga sem estourar memória).
	ch := make(chan [][]byte, 2*nW)

	go func() {
		defer close(ch)
		utils.Read(ctx, f, ch)
	}()

	var wg sync.WaitGroup
	wg.Add(nW)
	utils.Writer(ctx, nW, &wg, pool, ch)
	wg.Wait()

	fmt.Println("Tempo total:", time.Since(inicio))
}
