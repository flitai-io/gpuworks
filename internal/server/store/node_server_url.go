package store

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// ServerDialEndpoint reads where the server dials the node now and the token
// it proves itself with, "" when the row has none it can use. It reads on the
// read pool so reconnect and data-lane dials do not queue behind writes.
func (s *Store) ServerDialEndpoint(ctx context.Context, uuid string) (addr, secret string, err error) {
	var n Node
	err = s.reader().WithContext(ctx).Select("server_dial_address", "token").Where("uuid = ?", uuid).Take(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	secret, _ = n.PlaintextToken()
	return n.ServerDialAddress, secret, nil
}

// FillNodeServerDialAddress records addr as the address the server dials the
// node at only when the node has none yet. A dial reached the node there, but
// an operator may have changed the address while the dial was in flight
// (PUT /nodes/{uuid}/server-dial-address), and that change must stand.
func (s *Store) FillNodeServerDialAddress(uuid, addr string) error {
	res := s.db.Model(&Node{}).Where("uuid = ? AND (server_dial_address IS NULL OR server_dial_address = '')", uuid).Update("server_dial_address", addr)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		s.publishNode(uuid, "server_dial_address")
	}
	return nil
}
