package utils

import (
	"context"
	"encoding/binary"
	"io"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

// COPY binário: header PGCOPY + tuplas tipadas + trailer 0xFFFF.
// O channel continua com linhas CSV; o binário é montado aqui no pipe.
const copySQL = "COPY persons (nome, data_nascimento, profissao, email) FROM STDIN (FORMAT binary)"

// flushBytes: quando o buffer atinge esse tamanho, é enviado ao Pipe.
// É o "lote do envio pelo cano", não o lote do channel ([][]byte).
const flushBytes = 256 << 10 // 256 KB

// Assinatura PGCOPY + flags(0) + extensão(0). Obrigatório em FORMAT binary.
// https://www.postgresql.org/docs/current/sql-copy.html (Binary Format).
var pgCopyHeader = append(
	[]byte("PGCOPY\n\xff\r\n\x00"),
	0, 0, 0, 0,
	0, 0, 0, 0,
)

// Writer sobe nW workers. Quem chama deve fazer wg.Add(nW) antes.
func Writer(ctx context.Context, nW int, wg *sync.WaitGroup, pool *pgxpool.Pool, ch <-chan [][]byte) {
	for i := 0; i < nW; i++ {
		go func() {
			defer wg.Done()
			copyWorker(ctx, pool, ch)
		}()
	}
}

func copyWorker(ctx context.Context, pool *pgxpool.Pool, ch <-chan [][]byte) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		for range ch {
		}
		return
	}
	defer conn.Release()

	// pr = CopyFrom lê | pw = este worker escreve
	pr, pw := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		_, err := conn.Conn().PgConn().CopyFrom(ctx, pr, copySQL)
		errc <- err
	}()

	fail := func() {
		_ = pw.CloseWithError(io.ErrClosedPipe)
		<-errc
		for range ch {
		}
	}

	if _, err := pw.Write(pgCopyHeader); err != nil {
		fail()
		return
	}

	buf := make([]byte, 0, flushBytes+64*1024)
	for lote := range ch {
		for _, linha := range lote {
			nome, nasc, prof, email, ok := parseCSVLine(linha)
			if !ok {
				continue
			}
			days, ok := parseDateDays(nasc) // DD/MM/YYYY → int32 (época Postgres)
			if !ok {
				continue
			}
			buf = appendRow(buf, nome, prof, email, days)
			if len(buf) >= flushBytes {
				if _, err := pw.Write(buf); err != nil {
					fail()
					return
				}
				buf = buf[:0]
			}
		}
	}

	buf = binary.BigEndian.AppendUint16(buf, 0xFFFF) // trailer
	if _, err := pw.Write(buf); err != nil {
		_ = pw.CloseWithError(err)
		<-errc
		return
	}
	_ = pw.Close()
	<-errc
}

// appendRow monta uma tupla no formato binário do COPY.
// date = int32, dias desde 2000-01-01.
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
