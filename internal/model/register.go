package model

import "time"

type Register struct {
	Name           string
	DataNascimento time.Time
	Profissao      string
	Email          string
}
