package store

import "context"

const ExportPageSize = 16

func (s *Store) LastMessageID(ctx context.Context, w string) (int64, error) {
	var id int64
	e := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM messages WHERE workspace_id=?`, w).Scan(&id)
	return id, e
}
func (s *Store) MessagePage(ctx context.Context, w string, after, through int64) ([]Message, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT id,workspace_id,role,content,created_at FROM messages WHERE workspace_id=? AND id>? AND id<=? ORDER BY id LIMIT 16`, w, after, through)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var message Message
		if e = rows.Scan(&message.ID, &message.WorkspaceID, &message.Role, &message.Content, &message.CreatedAt); e != nil {
			return nil, e
		}
		out = append(out, message)
	}
	return out, rows.Err()
}
