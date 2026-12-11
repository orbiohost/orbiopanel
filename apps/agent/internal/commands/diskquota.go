package commands

import (
	"context"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxDiskLimitMB is 100 TiB.
const maxDiskLimitMB = 100 << 20

var (
	errInvalidDiskLimit = status.Error(codes.InvalidArgument, "invalid_disk_limit")
	errDiskLimit        = status.Error(codes.Internal, "disk_limit_failed")
)

// diskQuotaOn reports whether the file system of the account homes enforces
// user quotas and the agent may set them.
func (s *Service) diskQuotaOn() bool {
	return s.DiskQuota && s.host.isRoot() && s.host.diskQuotaOn(s.Accounts.Root)
}

// SetDiskLimit sets how much the account's Linux user may store on the file
// system that holds the homes (a kernel user quota); 0 removes the limit.
// Nothing happens when that file system has no quotas: the answer says so.
func (s *Service) SetDiskLimit(_ context.Context, req *agentv1.SetDiskLimitRequest) (*agentv1.SetDiskLimitResponse, error) {
	_, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if req.GetLimitMb() > maxDiskLimitMB {
		return nil, errInvalidDiskLimit
	}
	if !s.DiskQuota {
		return &agentv1.SetDiskLimitResponse{}, nil
	}
	if !s.host.isRoot() {
		return nil, errNotRoot
	}
	if !s.host.diskQuotaOn(s.Accounts.Root) {
		return &agentv1.SetDiskLimitResponse{}, nil
	}
	if err := s.host.setDiskLimit(s.Accounts.Root, uid, req.GetLimitMb()); err != nil {
		return nil, errDiskLimit
	}
	return &agentv1.SetDiskLimitResponse{Enforced: true}, nil
}
