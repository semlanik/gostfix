package apiv1

import (
	"slices"
	"testing"
)

// Programs of others use these names, so changes have to be deliberate.
func TestMethodsAreKnown(t *testing.T) {
	want := []string{
		"MailService.GetAccount", "MailService.ListFolders", "MailService.GetFolderStat", "MailService.ListMails",
		"MailService.GetMail", "MailService.UpdateMail", "MailService.DeleteMail", "MailService.GetTrash", "MailService.EmptyTrash", "MailService.SendMail",
		"MailService.DownloadAttachment", "MailService.Subscribe",
		"SettingsService.UpdateAccount", "SettingsService.GetEncryption", "SettingsService.SetEncryption",
		"SettingsService.CreateRecoveryKey", "SettingsService.UnlockKeys", "SettingsService.SetSending",
		"RegistrationService.CheckName",
	}
	var got []string
	services := File_gostfix_v1_api_proto.Services()
	for i := range services.Len() {
		for j := range services.Get(i).Methods().Len() {
			got = append(got, string(services.Get(i).Name())+"."+string(services.Get(i).Methods().Get(j).Name()))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("methods: %q", got)
	}
}
