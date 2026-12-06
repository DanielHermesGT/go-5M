package main

import (
	"context"
	"fmt"
	"go5m/internal/model"
	"go5m/internal/utils"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const dsn = "postgres://dgo:dgo@localhost:5432/dgo?sslmode=disable"

func main() {
	inicio := time.Now()

	nW := 12 // threads de hardware desta máquina (runtime.NumCPU())
	ctx := context.Background()

	// Um pool com uma conexão por worker.
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		panic(err)
	}
	cfg.MaxConns = int32(nW)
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

	// A capacidade é em lotes: 2 lotes por worker (cada lote tem utils.BatchSize registros).
	r := make(chan []model.Register, 2*nW)

	info, err := f.Stat()
	if err != nil {
		panic(err)
	}
	go func() {
		defer close(r)
		utils.Read(ctx, f, info.Size(), r)
	}()

	var wg sync.WaitGroup
	wg.Add(nW)
	utils.Writer(ctx, nW, &wg, pool, r)

	wg.Wait()
	fmt.Println("Tempo total:", time.Since(inicio))
}
