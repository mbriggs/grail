package mailbox

import (
	"context"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

const ticketLimit = 64 << 10

const ticketSchema = `
CREATE TABLE tickets(id bigserial PRIMARY KEY, agent bigint);
CREATE TABLE ticket_parts(
 ticket bigint REFERENCES tickets, position int, kind text NOT NULL,
 filename text NOT NULL, cid text NOT NULL, data bytea NOT NULL, PRIMARY KEY(ticket,position)
);`

// This mailbox accepts the mixed, related and alternative envelopes sent by the
// shop. The relay separately caps raw bytes, including headers and framing.
func (m ticketsMailbox) Process(ctx context.Context) error {
	var id int64
	if err := record.ScanRow(ctx, m.Tx, "INSERT INTO tickets DEFAULT VALUES RETURNING id", nil, &id); err != nil {
		return err
	}
	return m.storeParts(ctx, id)
}

func (m ticketsMailbox) storeParts(ctx context.Context, id int64) error {
	position := 0
	return (MIME{MaxBytes: ticketLimit}).Walk(m.Mail, func(p Part) error {
		position++
		_, err := m.Tx.Exec(ctx, "INSERT INTO ticket_parts VALUES ($1,$2,$3,$4,$5,$6)", id, position, p.Kind, p.Name, p.CID, p.Data)
		return err
	})
}

// Ticket assignment comes from the support desk. Mail headers and content
// IDs confer no access, even if two customers send identical references.
func ticketImage(ctx context.Context, db pg.DB, agent, ticket int64, ref string) ([]byte, error) {
	var data []byte
	err := db.QueryRow(ctx, `SELECT data FROM ticket_parts JOIN tickets ON tickets.id=ticket
 WHERE agent=$1 AND ticket=$2 AND kind='image/png' AND cid<>'' AND 'cid:'||cid=$3`, agent, ticket, ref).Scan(&data)
	return data, err
}
