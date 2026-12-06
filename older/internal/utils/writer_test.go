package utils

import (
	"go5m/internal/model"
	"regexp"
	"testing"
)

func TestFiltraValidosRemoveEmailInvalido(t *testing.T) {
	casos := []struct {
		email string
		ok    bool
	}{
		{"ana@x.com", true},
		{"bia.silva+1@mail.com.br", true},
		{"semarroba.com", false},
		{"@dominio.com", false},
		{"duplo@@dominio.com", false},
		{"a@b@c.com", false},
		{"c@d", false},
		{"c@.com", false},
		{"c@d.", false},
		{"c@a..b", true}, // aceito pelo regex original também
		{"c d@e.com", false},
		{"c\td@e.com", false},
		{"c@e.com\r", false},
		{"", false},
	}

	re := regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	for _, c := range casos {
		if got := emailValido(c.email); got != c.ok {
			t.Errorf("emailValido(%q) = %v, esperado %v", c.email, got, c.ok)
		}
		if gotRe := re.MatchString(c.email); gotRe != c.ok {
			t.Errorf("premissa: regex(%q) = %v, esperado %v", c.email, gotRe, c.ok)
		}
	}

	lote := []model.Register{
		{Name: "Ana", Email: "ana@x.com"},
		{Name: "Sem arroba", Email: "semarroba.com"},
		{Name: "Bia", Email: "bia.silva+1@mail.com.br"},
	}
	validos := filtraValidos(lote)
	if len(validos) != 2 || validos[0].Name != "Ana" || validos[1].Name != "Bia" {
		t.Fatalf("validos = %+v, esperado Ana e Bia", validos)
	}
}

func TestFiltraValidosLoteSoInvalido(t *testing.T) {
	lote := []model.Register{{Name: "X", Email: "x"}, {Name: "Y", Email: "y@"}}
	if validos := filtraValidos(lote); len(validos) != 0 {
		t.Fatalf("esperava 0 válidos, vieram %d", len(validos))
	}
}
