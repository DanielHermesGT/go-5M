package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"go5m/internal/utils"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultDSN = "postgres://dgo:dgo@localhost:5432/dgo?sslmode=disable"
	csvPath    = "data.csv"
)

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

	info, err := os.Stat(csvPath)
	if err != nil {
		panic(err)
	}
	headerEnd, err := utils.FindHeaderEnd(csvPath)
	if err != nil {
		panic(err)
	}

	// Arquitetura chunks: cada worker lê uma faixa de bytes do CSV + 1 COPY.
	// Sem channel global de linhas (diferente do go-5M-last caso 1).
	if err := utils.RunChunks(ctx, pool, csvPath, nW, headerEnd, info.Size()); err != nil {
		panic(err)
	}

	fmt.Println("Tempo total:", time.Since(inicio))
}
