package web

import (
	"time"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"

	"google.golang.org/grpc"
)

func (a *mailAPI) Subscribe(request *apiv1.SubscribeRequest, stream grpc.ServerStreamingServer[apiv1.SubscribeResponse]) error {
	ctx := stream.Context()
	call := callOf(ctx)
	wn := a.s.notifier
	if err := a.s.ownMailbox(call.user, request.Mailbox); err != nil {
		return err
	}

	c := newSubscriber(call.user, call.token)
	if !wn.add(request.Mailbox, c) {
		return errUnavailable
	}
	defer wn.remove(request.Mailbox, c)

	// Each message gives the page time until after the next one.
	send := func(m *apiv1.SubscribeResponse) error {
		call.limitWriting(wn.ping + wn.writeTimeout)
		return stream.Send(m)
	}
	keepAlive := &apiv1.SubscribeResponse{Event: &apiv1.SubscribeResponse_KeepAlive{KeepAlive: &apiv1.KeepAlive{}}}
	// The page knows then that it doesn't miss anything from now on.
	if err := send(keepAlive); err != nil {
		return err
	}

	ticker := time.NewTicker(wn.ping)
	defer ticker.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			if wn.isClosed() {
				return errUnavailable
			}
			return errSignedOut
		case <-ticker.C:
			// The session may have expired, or gostfixmanage ended it. A database
			// that doesn't answer says nothing about it.
			if ok, err := a.s.authenticator.Check(call.user, call.token); err == nil && !ok {
				a.s.endSession(call.user, call.token)
				return errSignedOut
			}
			err = send(keepAlive)
		case data := <-c.events:
			if m := eventMessage(data); m != nil {
				err = send(m)
			}
		}
		if err != nil {
			return err
		}
	}
}

func eventMessage(data any) *apiv1.SubscribeResponse {
	switch event := data.(type) {
	case *common.MailMetadata:
		return &apiv1.SubscribeResponse{Event: &apiv1.SubscribeResponse_NewMail{NewMail: mailSummary(event)}}
	case []*common.FolderStat:
		stats := &apiv1.FolderStats{}
		for _, stat := range event {
			if stat != nil {
				stats.Folders = append(stats.Folders, &apiv1.FolderStat{Folder: stat.Folder, Total: stat.Total, Unread: stat.Unread})
			}
		}
		return &apiv1.SubscribeResponse{Event: &apiv1.SubscribeResponse_Stats{Stats: stats}}
	}
	return nil
}
