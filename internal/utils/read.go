package utils

import (
	"bufio"
	"bytes"
	"context"
	"go5m/internal/model"
	"io"
	"sync"
)

// BatchSize é a quantidade de registros enviados por vez no channel. Cada lote
// vira um único COPY no banco.
const BatchSize = 5000

// NumReaders é a quantidade de goroutines que leem o arquivo em paralelo,
// cada uma numa faixa diferente. A ordem dos lotes deixa de ser a do arquivo,
// o que não importa para o COPY.
const NumReaders = 4

// BufferSize é o tamanho do buffer de cada leitor.
const BufferSize = 1 << 20

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Read divide f em NumReaders faixas de bytes, alinha os cortes na próxima
// quebra de linha e lê as faixas em paralelo. Para arquivos pequenos (menores
// que 4 KB), usa um leitor só. Linhas inválidas e erros de leitura são
// descartados em silêncio.
func Read(ctx context.Context, f io.ReaderAt, tamanho int64, r chan<- []model.Register) {
	inicio, ok := inicioAposCabecalho(f, tamanho)
	if !ok {
		return // arquivo vazio ou só cabeçalho
	}

	restante := tamanho - inicio
	nLeitores := NumReaders
	if restante < 4096 {
		nLeitores = 1
	}

	// Calcula [ini, fim) de cada faixa, ajustando os cortes internos para logo
	// depois do próximo '\n'. Assim nenhuma linha é cortada nem lida duas vezes.
	cortes := make([]int64, nLeitores+1)
	cortes[0] = inicio
	cortes[nLeitores] = tamanho
	for i := 1; i < nLeitores; i++ {
		pos := inicio + (restante*int64(i))/int64(nLeitores)
		cortes[i] = proximoInicioDeLinha(f, pos, tamanho)
	}

	var wg sync.WaitGroup
	for i := 0; i < nLeitores; i++ {
		ini, fim := cortes[i], cortes[i+1]
		if ini >= fim {
			continue
		}
		wg.Add(1)
		go func(ini, fim int64) {
			defer wg.Done()
			secao := io.NewSectionReader(f, ini, fim-ini)
			leFaixa(ctx, bufio.NewReaderSize(secao, BufferSize), r)
		}(ini, fim)
	}
	wg.Wait()
}

// inicioAposCabecalho devolve a posição do primeiro byte depois da primeira
// linha (descartando o BOM UTF-8, se houver). Retorna false se não houver dados.
func inicioAposCabecalho(f io.ReaderAt, tamanho int64) (int64, bool) {
	if tamanho == 0 {
		return 0, false
	}
	var buf [4096]byte
	n, _ := f.ReadAt(buf[:], 0)
	dados := buf[:n]
	offset := int64(0)
	if bytes.HasPrefix(dados, utf8BOM) {
		dados = dados[len(utf8BOM):]
		offset = int64(len(utf8BOM))
	}
	i := bytes.IndexByte(dados, '\n')
	if i < 0 {
		return 0, false
	}
	pos := offset + int64(i) + 1
	return pos, pos < tamanho
}

// proximoInicioDeLinha avança a partir de pos até logo depois do próximo '\n'
// (ou devolve tamanho se não houver mais quebras até o fim).
func proximoInicioDeLinha(f io.ReaderAt, pos, tamanho int64) int64 {
	var buf [4096]byte
	for pos < tamanho {
		n, err := f.ReadAt(buf[:], pos)
		if n > 0 {
			if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
				return pos + int64(i) + 1
			}
			pos += int64(n)
		}
		if err != nil {
			break
		}
	}
	return tamanho
}

// leFaixa lê uma faixa já alinhada em quebras de linha, linha a linha, e envia
// lotes de até BatchSize registros.
func leFaixa(ctx context.Context, b *bufio.Reader, r chan<- []model.Register) {
	lote := make([]model.Register, 0, BatchSize)

	for {
		linha, err := b.ReadSlice('\n')
		fim := err != nil

		linha = bytes.TrimRight(linha, "\r\n")
		if err == nil || err == io.EOF {
			if reg, perr := parseLine(string(linha)); perr == nil {
				lote = append(lote, reg)
			}
		}

		if len(lote) == BatchSize || (fim && len(lote) > 0) {
			select {
			case r <- lote:
			case <-ctx.Done():
				return
			}
			lote = make([]model.Register, 0, BatchSize)
		}

		if fim {
			return
		}
	}
}
