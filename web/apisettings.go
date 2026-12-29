package web

import (
	"context"
	"errors"
	"log"

	apiv1 "gostfix/api/gostfix/v1"
	"gostfix/common"
	"gostfix/utils"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type settingsAPI struct {
	apiv1.UnimplementedSettingsServiceServer
	s *Server
}

func (a *settingsAPI) UpdateAccount(ctx context.Context, request *apiv1.UpdateAccountRequest) (*apiv1.UpdateAccountResponse, error) {
	call := callOf(ctx)
	if request.Password != "" && !utils.ValidPassword(request.Password) {
		return nil, status.Error(codes.InvalidArgument, passwordRule)
	}
	// The storage would ignore such a name without a word.
	if name := request.FullName; name != "" && (len(name) >= 128 || !utils.RegExpUtilsInstance().FullNameChecker.MatchString(name)) {
		return nil, status.Error(codes.InvalidArgument, "The name isn't allowed")
	}
	// It checks the old password.
	if err := a.s.storage.ChangeUser(call.user, request.OldPassword, request.Password, request.FullName); err != nil {
		return nil, storageError("update the account", err)
	}
	if request.Password != "" {
		// Somebody else may be signed in, that is a reason for a new password.
		err := a.s.authenticator.LogoutOthers(call.user, call.token)
		a.s.keys.removeOthers(call.user, call.token)
		a.s.notifier.closeOthers(call.user, call.token)
		if err != nil {
			log.Printf("Unable to end the other sessions: %v", err)
			return nil, status.Error(codes.Internal, "The password was changed, but other sessions couldn't be signed out")
		}
	}
	return &apiv1.UpdateAccountResponse{}, nil
}

func (a *settingsAPI) GetEncryption(ctx context.Context, _ *apiv1.GetEncryptionRequest) (*apiv1.GetEncryptionResponse, error) {
	user := callOf(ctx).user
	mailboxes, err := a.s.storage.Encryption(user)
	if err != nil {
		return nil, storageError("read the encryption settings", err)
	}
	open := a.s.keys.get(user) != nil
	answer := &apiv1.GetEncryptionResponse{Allowed: !a.s.activeConfig().EncryptionForbidden}
	for _, m := range mailboxes {
		if !open && m.State != common.EncryptionOff {
			answer.Locked = true
		}
		answer.Mailboxes = append(answer.Mailboxes, &apiv1.MailboxEncryption{
			Mailbox: m.Email, State: string(m.State), Total: uint32(m.Total),
			Remaining: uint32(m.Remaining), Failed: uint32(m.Failed), Waiting: m.Waiting,
		})
	}
	return answer, nil
}

func (a *settingsAPI) SetEncryption(ctx context.Context, request *apiv1.SetEncryptionRequest) (*apiv1.SetEncryptionResponse, error) {
	call := callOf(ctx)
	recovery, key, err := a.s.storage.SetEncryption(call.user, request.Password, request.Mailbox, request.On)
	if err != nil {
		return nil, a.s.encryptionFailed(call.user, err)
	}
	if key == nil { // turned off without the keys
		a.s.keys.lock(call.user)
	}
	a.s.keys.put(call.user, call.token, key)
	return &apiv1.SetEncryptionResponse{RecoveryKey: recovery}, nil
}

func (a *settingsAPI) CreateRecoveryKey(ctx context.Context, request *apiv1.CreateRecoveryKeyRequest) (*apiv1.CreateRecoveryKeyResponse, error) {
	user := callOf(ctx).user
	recovery, err := a.s.storage.NewRecoveryKey(user, request.Password)
	if err != nil {
		return nil, a.s.encryptionFailed(user, err)
	}
	return &apiv1.CreateRecoveryKeyResponse{RecoveryKey: recovery}, nil
}

func (a *settingsAPI) UnlockKeys(ctx context.Context, request *apiv1.UnlockKeysRequest) (*apiv1.UnlockKeysResponse, error) {
	call := callOf(ctx)
	key, err := a.s.storage.RecoverKeys(call.user, request.Password, request.RecoveryKey)
	if err != nil {
		return nil, a.s.encryptionFailed(call.user, err)
	}
	a.s.keys.put(call.user, call.token, key)
	a.s.storage.ResumeConversions(call.user, key)
	return &apiv1.UnlockKeysResponse{}, nil
}

func (a *settingsAPI) SetSending(ctx context.Context, request *apiv1.SetSendingRequest) (*apiv1.SetSendingResponse, error) {
	if err := a.s.storage.SetSending(callOf(ctx).user, request.Mailbox, request.On); err != nil {
		return nil, storageError("change who can send", err)
	}
	return &apiv1.SetSendingResponse{}, nil
}

// encryptionFailed also forgets keys that the storage doesn't accept anymore.
func (s *Server) encryptionFailed(user string, err error) error {
	if errors.Is(err, common.ErrKeysLocked) {
		s.keys.lock(user)
	}
	return storageError("change the encryption", err)
}
