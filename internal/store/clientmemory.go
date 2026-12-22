package store

// ClientMemory is what the last refresh kept of each torrent client, by the id
// it was kept under. The api package says what is in it.
func (d *DB) ClientMemory() (map[string]string, error) {
	rows, err := d.sql.Query(`SELECT id, seen FROM client_memory`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, seen string
		if err := rows.Scan(&id, &seen); err != nil {
			return nil, err
		}
		out[id] = seen
	}
	return out, rows.Err()
}

// SetClientMemory replaces all of it.
func (d *DB) SetClientMemory(memory map[string]string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM client_memory`); err != nil {
		return err
	}
	for id, seen := range memory {
		if _, err := tx.Exec(`INSERT INTO client_memory (id, seen) VALUES (?, ?)`, id, seen); err != nil {
			return err
		}
	}
	return tx.Commit()
}
