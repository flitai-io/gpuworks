package appentry

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Ticket answers the console's ticket endpoint: the one-time URL opening
// instance id's web interface on its entry port, for the session
// sessionHash of user userID at the console origin consoleOrigin. The
// instance is given an entry port first when it has none. Refusals are
// product errors: those of Instances.EntryPortFor, APP_ENTRY_NOT_CONFIGURED,
// APP_ENTRY_BUSY.
func (s *Service) Ticket(_ context.Context, id, consoleOrigin, sessionHash string, userID uint) (dto.AppTicket, error) {
	target, port, err := s.instances.EntryPortFor(id)
	if err != nil {
		return dto.AppTicket{}, err
	}
	url, err := s.IssueTicket(TicketRequest{InstanceID: target.ID, EntryPort: port, ConsoleOrigin: consoleOrigin,
		SessionHash: sessionHash, UserID: userID})
	switch {
	case errors.Is(err, ErrNotConfigured):
		return dto.AppTicket{}, messages.WrapProductError(messages.ErrorAppEntryNotConfigured,
			"the server has no app entry ports (apps_listen in server.yaml)", nil, err)
	case errors.Is(err, ErrTicketsFull):
		return dto.AppTicket{}, messages.WrapProductError(messages.ErrorAppEntryBusy,
			"too many app tickets are waiting to be used; retry shortly", nil, err)
	case err != nil:
		return dto.AppTicket{}, err
	}
	return dto.AppTicket{URL: url, EntryPort: port}, nil
}
