package utils

import (
	"bufio"
	"context"
	"errors"
	"io"
)

// BatchSize: linhas por envio no channel (menos sends = menos disputa).
const BatchSize = 5000

// BufferSize: buffer do bufio ao ler o arquivo (~1 MiB).
const BufferSize = 1 << 20

// approxLine: estimativa de bytes por linha para pré-dimensionar o backing do lote.
const approxLine = 96

// Read lê f sequencialmente, descarta BOM e cabeçalho, e envia lotes de até
// BatchSize linhas cruas ([]byte). Não faz parse — isso fica nos workers.
//
// Cada lote tem seu próprio backing: as []byte das linhas são subfatias desse
// bloco. Assim não dependemos do buffer interno do bufio (inválido no próximo
// ReadSlice) e evitamos uma alocação por linha.
func Read(ctx context.Context, f io.Reader, ch chan<- [][]byte) {
	br := bufio.NewReaderSize(f, BufferSize)

	// BOM UTF-8 opcional (só no início).
	if p, err := br.Peek(3); err == nil && len(p) == 3 &&
		p[0] == 0xEF && p[1] == 0xBB && p[2] == 0xBF {
		_, _ = br.Discard(3)
	}
	// Cabeçalho.
	if _, err := readLine(br); err != nil {
		return
	}

	lines := make([][]byte, 0, BatchSize)
	backing := make([]byte, 0, BatchSize*approxLine)

	send := func() bool {
		select {
		case ch <- lines:
			lines = make([][]byte, 0, BatchSize)
			backing = make([]byte, 0, BatchSize*approxLine)
			return true
		case <-ctx.Done():
			return false
		}
	}

	for {
		linha, err := readLine(br)

		if len(linha) > 0 {
			start := len(backing)
			backing = append(backing, linha...)
			// Fatia com cap=len para o append no worker não bagunçar o backing.
			lines = append(lines, backing[start:len(backing):len(backing)])
		}

		cheio := len(lines) == BatchSize
		fim := err != nil
		if cheio || (fim && len(lines) > 0) {
			if !send() {
				return
			}
		}
		if fim {
			return
		}
	}
}

// readLine devolve a linha sem \r/\n. Copia quando necessário (ReadSlice
// reutiliza o buffer interno; linhas > buffer caem em ReadBytes).
func readLine(br *bufio.Reader) ([]byte, error) {
	linha, err := br.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		// Linha maior que o buffer: junta o resto numa cópia.
		full := append([]byte(nil), linha...)
		rest, err2 := br.ReadBytes('\n')
		full = append(full, rest...)
		linha, err = full, err2
	}

	// EOF sem \n final: ainda processa o que veio.
	if len(linha) == 0 {
		return nil, err
	}

	// Trim \n e \r sem alocar (sobre a fatia/cópia atual).
	n := len(linha)
	if n > 0 && linha[n-1] == '\n' {
		n--
	}
	if n > 0 && linha[n-1] == '\r' {
		n--
	}
	return linha[:n], err
}
