package utils

import (
	"context"
	"go5m/internal/model"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var colunas = []string{"nome", "data_nascimento", "profissao", "email"}

// emailValido confere a mesma regra geral do regex ^[^@\s]+@[^@\s]+\.[^@\s]+$,
// sem o custo do pacote regexp: exatamente um '@', algo antes dele, pelo menos
// um '.' no domínio com texto dos dois lados, e nenhum espaço em branco.
func emailValido(e string) bool {
	at := strings.IndexByte(e, '@')
	if at <= 0 {
		return false
	}
	dom := e[at+1:]
	if strings.IndexByte(dom, '@') >= 0 {
		return false
	}
	dot := strings.LastIndexByte(dom, '.')
	if dot <= 0 || dot == len(dom)-1 {
		return false
	}
	for i := 0; i < len(e); i++ {
		switch e[i] {
		case ' ', '\t', '\n', '\r', '\v', '\f':
			return false
		}
	}
	return true
}

// filtraValidos devolve só os registros com e-mail válido, reaproveitando o
// próprio array do lote. Quem chama é o dono do lote, então isso é seguro.
func filtraValidos(lote []model.Register) []model.Register {
	validos := lote[:0]
	for _, reg := range lote {
		if emailValido(reg.Email) {
			validos = append(validos, reg)
		}
	}
	return validos
}

// Writer inicia nW workers. Cada um pega um lote do channel, descarta os
// e-mails inválidos e grava o resto com um COPY. Erros são descartados.
// Quem chama deve fazer wg.Add(nW) antes.
func Writer(ctx context.Context, nW int, wg *sync.WaitGroup, pool *pgxpool.Pool, r <-chan []model.Register) {
	for i := 0; i < nW; i++ {
		go func() {
			defer wg.Done()
			for lote := range r {
				validos := filtraValidos(lote)
				if len(validos) == 0 {
					continue
				}
				pool.CopyFrom(ctx, pgx.Identifier{"persons"}, colunas,
					pgx.CopyFromSlice(len(validos), func(i int) ([]any, error) {
						return []any{validos[i].Name, validos[i].DataNascimento, validos[i].Profissao, validos[i].Email}, nil
					}))
			}
		}()
	}
}
