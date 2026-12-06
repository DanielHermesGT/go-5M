package utils

// parseCSVLine faz um scan da linha CSV (sem \r\n) e devolve subfatias.
// Exige exatamente 4 campos e rejeita aspas. ok=false se inválida.
func parseCSVLine(line []byte) (nome, nasc, prof, email []byte, ok bool) {
	var idx [3]int
	n := 0
	for i, c := range line {
		switch c {
		case '"':
			return nil, nil, nil, nil, false
		case ',':
			if n >= 3 {
				return nil, nil, nil, nil, false
			}
			idx[n] = i
			n++
		}
	}
	if n != 3 {
		return nil, nil, nil, nil, false
	}
	return line[:idx[0]],
		line[idx[0]+1 : idx[1]],
		line[idx[1]+1 : idx[2]],
		line[idx[2]+1:],
		true
}

// parseDateDays converte "DD/MM/YYYY" em dias desde 2000-01-01 (epoch do date no Postgres).
func parseDateDays(s []byte) (int32, bool) {
	if len(s) != 10 || s[2] != '/' || s[5] != '/' {
		return 0, false
	}
	d0, d1 := s[0]-'0', s[1]-'0'
	m0, m1 := s[3]-'0', s[4]-'0'
	y0, y1, y2, y3 := s[6]-'0', s[7]-'0', s[8]-'0', s[9]-'0'
	if d0 > 9 || d1 > 9 || m0 > 9 || m1 > 9 || y0 > 9 || y1 > 9 || y2 > 9 || y3 > 9 {
		return 0, false
	}
	day := int(d0)*10 + int(d1)
	month := int(m0)*10 + int(m1)
	year := int(y0)*1000 + int(y1)*100 + int(y2)*10 + int(y3)
	if year < 1 || month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) {
		return 0, false
	}
	return daysFromCivil(year, month, day), true
}

// daysFromCivil: algoritmo de Howard Hinnant, ajustado para a época 2000-01-01.
func daysFromCivil(y, m, d int) int32 {
	if m <= 2 {
		y--
	}
	era := y / 400
	yoe := y - era*400
	doy := (153*((m+9)%12)+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return int32(era*146097 + doe - 719468 - 10957)
}

func daysInMonth(year, month int) int {
	switch month {
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	default:
		return 31
	}
}
