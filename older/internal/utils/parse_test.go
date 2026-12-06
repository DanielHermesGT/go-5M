package utils

import (
	"testing"
	"time"
)

// parseDate precisa se comportar como time.Parse("02/01/2006", s).
func TestParseDateIgualTimeParse(t *testing.T) {
	inicio := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	fim := time.Date(2100, 12, 31, 0, 0, 0, 0, time.UTC)

	for d := inicio; !d.After(fim); d = d.AddDate(0, 0, 1) {
		s := d.Format("02/01/2006")
		got, err := parseDate(s)
		if err != nil {
			t.Fatalf("parseDate(%q) retornou erro: %v", s, err)
		}
		if !got.Equal(d) {
			t.Fatalf("parseDate(%q) = %v, esperado %v", s, got, d)
		}
	}
}

func TestParseDateInvalidas(t *testing.T) {
	invalidas := []string{
		"", "1/1/2020", "01-01-2020", "aa/01/2020", "01/aa/2020", "01/01/20aa",
		"01/01/20", "01/01/20200", "00/01/2020", "01/00/2020", "32/01/2020",
		"01/13/2020", "31/02/2020", "30/02/2020", "29/02/2021", "31/04/2020",
		" 1/01/2020", "+1/01/2020",
	}
	for _, s := range invalidas {
		// Confere que o time.Parse também rejeita (o comportamento de referência).
		if _, err := time.Parse("02/01/2006", s); err == nil {
			t.Fatalf("premissa do teste errada: time.Parse aceitou %q", s)
		}
		if _, err := parseDate(s); err == nil {
			t.Errorf("parseDate(%q) deveria falhar", s)
		}
	}
}

func TestParseDateBissexto(t *testing.T) {
	if _, err := parseDate("29/02/2020"); err != nil {
		t.Errorf("29/02/2020 é válida: %v", err)
	}
}

func TestParseLine(t *testing.T) {
	reg, err := parseLine("Maria Costa Santos,01/02/1999,Contador,maria.costa1@outlook.com")
	if err != nil {
		t.Fatal(err)
	}
	if reg.Name != "Maria Costa Santos" || reg.Profissao != "Contador" ||
		reg.Email != "maria.costa1@outlook.com" ||
		!reg.DataNascimento.Equal(time.Date(1999, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("registro inesperado: %+v", reg)
	}

	invalidas := map[string]string{
		"poucos campos":  "a,01/02/1999,b",
		"campos demais":  "a,01/02/1999,b,c@d.com,extra",
		"com aspas":      `"a,b",01/02/1999,b,c@d.com`,
		"data inválida":  "a,31/02/1999,b,c@d.com",
		"data mal-feita": "a,1999-02-01,b,c@d.com",
	}
	for nome, linha := range invalidas {
		if _, err := parseLine(linha); err == nil {
			t.Errorf("%s: parseLine(%q) deveria falhar", nome, linha)
		}
	}
}
