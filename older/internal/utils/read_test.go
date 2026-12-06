package utils

import (
	"context"
	"fmt"
	"go5m/internal/model"
	"strings"
	"testing"
)

// leTudo executa Read sobre o conteúdo e devolve todos os registros recebidos.
// Como há vários leitores em paralelo, a ordem dos lotes não é fixa.
func leTudo(t *testing.T, conteudo string) []model.Register {
	t.Helper()

	r := make(chan []model.Register, 8)
	go func() {
		defer close(r)
		sr := strings.NewReader(conteudo)
		Read(context.Background(), sr, int64(len(conteudo)), r)
	}()

	var todos []model.Register
	for lote := range r {
		if len(lote) == 0 || len(lote) > BatchSize {
			t.Errorf("tamanho de lote inválido: %d", len(lote))
		}
		todos = append(todos, lote...)
	}
	return todos
}

func TestReadParaleloSemPerdaNemDuplicata(t *testing.T) {
	// Grande o bastante (> 4 KB) para acionar os NumReaders leitores em paralelo,
	// com tamanhos de linha variados para exercitar o alinhamento dos cortes.
	const n = 2*BatchSize + 203

	var sb strings.Builder
	sb.WriteString("\xEF\xBB\xBFnome,data_nascimento,profissao,email\r\n") // BOM + CRLF
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&sb, "Pessoa %d,01/02/1999,%s,p%d@x.com\r\n", i, strings.Repeat("x", i%40), i)
	}

	got := leTudo(t, sb.String())
	if len(got) != n {
		t.Fatalf("total de registros = %d, esperado %d", len(got), n)
	}

	vistos := make(map[string]int, n)
	for _, reg := range got {
		vistos[reg.Email]++
	}
	if len(vistos) != n {
		t.Fatalf("e-mails únicos = %d, esperado %d (houve perda ou duplicata num corte)", len(vistos), n)
	}
}

func TestReadUltimaLinhaSemQuebra(t *testing.T) {
	csv := "nome,data_nascimento,profissao,email\n" +
		"Ana,01/02/1999,Dev,a@x.com\n" +
		"Bia,02/03/2000,Dev,b@x.com" // sem \n no final

	if got := len(leTudo(t, csv)); got != 2 {
		t.Fatalf("total = %d, esperado 2", got)
	}
}

func TestReadIgnoraLinhasInvalidasEEmBranco(t *testing.T) {
	csv := "nome,data_nascimento,profissao,email\n" +
		"Ana,01/02/1999,Dev,a@x.com\n" +
		"\n" + // em branco
		"Bia,31/02/2000,Dev,b@x.com\n" + // data inválida
		"Caio,03/04/2001,Dev\n" + // poucos campos
		"Duda,04/05/2002,Dev,d@x.com\n"

	if got := len(leTudo(t, csv)); got != 2 {
		t.Fatalf("total = %d, esperado 2 (Ana e Duda)", got)
	}
}

func TestReadSoCabecalhoOuVazio(t *testing.T) {
	for _, csv := range []string{"nome,data_nascimento,profissao,email\n", "nome,data_nascimento,profissao,email", ""} {
		if got := len(leTudo(t, csv)); got != 0 {
			t.Fatalf("%q: total = %d, esperado 0", csv, got)
		}
	}
}
