package web

import (
	"context"

	apiv1 "gostfix/api/gostfix/v1"

	"google.golang.org/grpc/codes"
)

type registrationAPI struct {
	apiv1.UnimplementedRegistrationServiceServer
	s *Server
}

// CheckName is only for the page for the registration, others would find out who
// has a mailbox here.
func (a *registrationAPI) CheckName(_ context.Context, request *apiv1.CheckNameRequest) (*apiv1.CheckNameResponse, error) {
	if !a.s.activeConfig().RegistrationEnabled {
		return nil, apiError(codes.PermissionDenied, apiv1.Reason_REASON_REGISTRATION_DISABLED, "Registration is disabled on this server")
	}
	available, _ := a.s.checkEmail(request.Name)
	return &apiv1.CheckNameResponse{Available: available}, nil
}
