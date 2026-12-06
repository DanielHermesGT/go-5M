package utils

import (
	"errors"
	"fmt"
	"go5m/internal/model"
	"strings"
	"time"
)

var (
	errCampos = errors.New("quantidade de campos diferente de 4")
	errAspas  = errors.New("campo com aspas não é suportado")
	errData   = errors.New("data fora do formato dd/MM/yyyy")
)

// parseLine converte uma linha (sem \r\n) no formato
// nome,data_nascimento,profissao,email em um model.Register.
//
// Não usa encoding/csv: assume que nenhum campo tem vírgula ou aspas
// (o arquivo gerado por command/gerar_csv.sh não tem). Linhas com aspas são
// rejeitadas em vez de interpretadas errado.
//
// Os 3 campos de texto apontam para a mesma string da linha (sem cópia).
func parseLine(line string) (model.Register, error) {
	if strings.IndexByte(line, '"') >= 0 {
		return model.Register{}, errAspas
	}

	var campos [4]string
	resto := line
	for i := 0; i < 3; i++ {
		j := strings.IndexByte(resto, ',')
		if j < 0 {
			return model.Register{}, errCampos
		}
		campos[i] = resto[:j]
		resto = resto[j+1:]
	}
	if strings.IndexByte(resto, ',') >= 0 {
		return model.Register{}, errCampos
	}
	campos[3] = resto

	data, err := parseDate(campos[1])
	if err != nil {
		return model.Register{}, fmt.Errorf("%w: %q", err, campos[1])
	}

	return model.Register{
		Name:           campos[0],
		DataNascimento: data,
		Profissao:      campos[2],
		Email:          campos[3],
	}, nil
}

// parseDate converte "dd/MM/yyyy" em time.Time (UTC, meia-noite), com o mesmo
// resultado de time.Parse("02/01/2006", s), sem interpretar o layout a cada chamada.
func parseDate(s string) (time.Time, error) {
	if len(s) != 10 || s[2] != '/' || s[5] != '/' {
		return time.Time{}, errData
	}

	dia, ok1 := atoi(s[0:2])
	mes, ok2 := atoi(s[3:5])
	ano, ok3 := atoi(s[6:10])
	if !ok1 || !ok2 || !ok3 {
		return time.Time{}, errData
	}

	// time.Date normaliza valores fora do intervalo (31/02 vira 03/03),
	// então confere se o dia e o mês continuam os mesmos.
	t := time.Date(ano, time.Month(mes), dia, 0, 0, 0, 0, time.UTC)
	if t.Day() != dia || int(t.Month()) != mes {
		return time.Time{}, errData
	}
	return t, nil
}

// atoi converte uma string só com dígitos em int.
func atoi(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}
