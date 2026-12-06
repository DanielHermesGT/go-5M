package utils

import (
	"bufio"
	"errors"
	"io"
	"os"
)

// BufferSize: buffer do bufio ao ler o pedaço do arquivo (~1 MiB).
const BufferSize = 1 << 20

// FindHeaderEnd devolve o offset logo após a primeira linha (cabeçalho).
// BOM UTF-8, se existir, entra nessa primeira linha e é descartado com ela.
func FindHeaderEnd(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 64*1024)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	return int64(len(line)), nil
}

// readLine devolve a linha ainda com \n (para avançar pos) e erro do reader.
// Em ErrBufferFull, junta numa cópia própria.
func readLine(br *bufio.Reader) ([]byte, error) {
	linha, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		full := append([]byte(nil), linha...)
		rest, err2 := br.ReadBytes('\n')
		return append(full, rest...), err2
	}
	return linha, err
}

func trimEOL(b []byte) []byte {
	n := len(b)
	if n > 0 && b[n-1] == '\n' {
		n--
	}
	if n > 0 && b[n-1] == '\r' {
		n--
	}
	return b[:n]
}
