package utils

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	copySQL    = "COPY persons (nome, data_nascimento, profissao, email) FROM STDIN (FORMAT binary)"
	flushBytes = 256 << 10 // 256 KB — lote de envio no pipe
)

// Assinatura PGCOPY + flags(0) + extensão(0).
var pgCopyHeader = append(
	[]byte("PGCOPY\n\xff\r\n\x00"),
	0, 0, 0, 0,
	0, 0, 0, 0,
)

// RunChunks divide o arquivo (após o cabeçalho) em nW faixas de bytes.
// Cada worker abre o CSV, alinha na borda de linha, e faz UM COPY binário
// do seu pedaço. Não há channel global de linhas.
//
// Regra: a linha pertence ao worker em cujo intervalo [start,end) ela começa.
func RunChunks(ctx context.Context, pool *pgxpool.Pool, path string, nW int, headerEnd, fileSize int64) error {
	if nW <= 0 {
		return errors.New("nW deve ser > 0")
	}
	dataSize := fileSize - headerEnd
	if dataSize <= 0 {
		return nil
	}

	var wg sync.WaitGroup
	errc := make(chan error, nW)

	wg.Add(nW)
	for i := 0; i < nW; i++ {
		chunkStart := headerEnd + (dataSize*int64(i))/int64(nW)
		chunkEnd := headerEnd + (dataSize*int64(i+1))/int64(nW)
		go func(cStart, cEnd int64) {
			defer wg.Done()
			if err := copyChunk(ctx, pool, path, headerEnd, cStart, cEnd); err != nil {
				errc <- err
			}
		}(chunkStart, chunkEnd)
	}

	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			return err
		}
	}
	return nil
}

func copyChunk(
	ctx context.Context,
	pool *pgxpool.Pool,
	path string,
	headerEnd, chunkStart, chunkEnd int64,
) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var pos int64
	var br *bufio.Reader

	if chunkStart <= headerEnd {
		if _, err := f.Seek(headerEnd, io.SeekStart); err != nil {
			return err
		}
		br = bufio.NewReaderSize(f, BufferSize)
		pos = headerEnd
	} else {
		// -1: se a linha começa exatamente em chunkStart, o byte anterior é \n.
		if _, err := f.Seek(chunkStart-1, io.SeekStart); err != nil {
			return err
		}
		br = bufio.NewReaderSize(f, BufferSize)
		discard, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		pos = (chunkStart - 1) + int64(len(discard))
	}

	if pos >= chunkEnd {
		return nil
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	pr, pw := io.Pipe()
	copyErr := make(chan error, 1)
	go func() {
		_, err := conn.Conn().PgConn().CopyFrom(ctx, pr, copySQL)
		copyErr <- err
	}()

	fail := func(err error) error {
		_ = pw.CloseWithError(err)
		cerr := <-copyErr
		if err != nil {
			return err
		}
		return cerr
	}

	if _, err := pw.Write(pgCopyHeader); err != nil {
		return fail(err)
	}

	buf := make([]byte, 0, flushBytes+64*1024)

	for pos < chunkEnd {
		line, rerr := readLine(br)
		if len(line) > 0 {
			pos += int64(len(line))
			trimmed := trimEOL(line)
			if len(trimmed) > 0 {
				nome, nasc, prof, email, ok := parseCSVLine(trimmed)
				if ok {
					if days, dok := parseDateDays(nasc); dok {
						buf = appendRow(buf, nome, prof, email, days)
						if len(buf) >= flushBytes {
							if _, err := pw.Write(buf); err != nil {
								return fail(err)
							}
							buf = buf[:0]
						}
					}
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return fail(rerr)
		}
	}

	buf = binary.BigEndian.AppendUint16(buf, 0xFFFF)
	if _, err := pw.Write(buf); err != nil {
		_ = pw.CloseWithError(err)
		return <-copyErr
	}
	_ = pw.Close()
	return <-copyErr
}

func appendRow(b []byte, nome, prof, email []byte, days int32) []byte {
	b = binary.BigEndian.AppendUint16(b, 4)
	b = binary.BigEndian.AppendUint32(b, uint32(len(nome)))
	b = append(b, nome...)
	b = binary.BigEndian.AppendUint32(b, 4)
	b = binary.BigEndian.AppendUint32(b, uint32(days))
	b = binary.BigEndian.AppendUint32(b, uint32(len(prof)))
	b = append(b, prof...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(email)))
	b = append(b, email...)
	return b
}
