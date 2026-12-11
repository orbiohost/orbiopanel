package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/validate"
)

// Panel users (PLAN §18): admins manage everybody, resellers the customers
// they added. Nobody sets or sees another user's password: a new user gets
// an email with a link to choose one.

type userBody struct {
	ID         uuid.UUID  `json:"id"`
	Email      string     `json:"email"`
	Name       string     `json:"name"`
	Role       string     `json:"role" enum:"admin,reseller,user"`
	Status     string     `json:"status" enum:"invited,active,disabled" doc:"invited: has not chosen a password yet"`
	ResellerID *uuid.UUID `json:"reseller_id,omitempty"`
	Reseller   string     `json:"reseller,omitempty" doc:"The name of the reseller who manages this user"`
	Accounts   int64      `json:"accounts" doc:"Hosting accounts this user owns"`
	Users      int64      `json:"users" doc:"Users this reseller manages"`
	TwoFactor  bool       `json:"two_factor" doc:"Has an authenticator app or a passkey"`
	LastLogin  *time.Time `json:"last_login,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

func userStatus(u sqlc.User) string {
	if u.Status == "active" && u.PasswordHash == nil {
		return "invited"
	}
	return u.Status
}

func toUserBody(u sqlc.User) userBody {
	return userBody{ID: u.ID, Email: u.Email, Name: u.Name, Role: u.Role, Status: userStatus(u), ResellerID: u.ParentID, CreatedAt: u.CreatedAt}
}

type userOut struct{ Body userBody }

type userIDIn struct {
	ID uuid.UUID `path:"id"`
}

// isAPIError tells a refusal from a failure.
func isAPIError(err error) bool {
	var se huma.StatusError
	return errors.As(err, &se)
}

// changeUser loads the user, checks that the caller may change them and runs
// fn while no other change to users can run. Whatever needs a database
// connection of its own comes before: one that waits for a second connection
// while it holds the lock could wait for ever.
func (s *Server) changeUser(ctx context.Context, id uuid.UUID, reauth bool, fn func(q *sqlc.Queries, p *reqctx.Principal, u sqlc.User) (sqlc.User, error)) (sqlc.User, error) {
	if _, err := s.active(ctx); err != nil {
		return sqlc.User{}, err
	}
	u, err := s.Q.GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, errNotFound()
	} else if err != nil {
		return u, errInternal()
	}
	p, err := s.authorize(ctx, authz.UserWrite, authz.Resource{OwnerID: &u.ID, OwnerParentID: u.ParentID}, "user", id.String())
	if err != nil {
		return u, err
	}
	if u.ID == p.UserID {
		return u, apiErr(http.StatusConflict, "user_is_self")
	}
	if reauth {
		if err := s.requireReauth(p); err != nil {
			return u, err
		}
	}
	if err := s.limit(ctx, ratelimit.UsersPerUser, p.UserID.String()); err != nil {
		return u, err
	}
	var out sqlc.User
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := s.Q.WithTx(tx)
		if err := q.LockUserChanges(ctx); err != nil {
			return err
		}
		// Again, as it is now that nobody else can change it.
		u, err := q.GetUserByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound()
		} else if err != nil {
			return err
		}
		if !authz.Can(p, authz.UserWrite, authz.Resource{OwnerID: &u.ID, OwnerParentID: u.ParentID}) {
			return errNotFound()
		}
		out, err = fn(q, p, u)
		return err
	})
	if err != nil && !isAPIError(err) {
		s.Log.Error("users.change", "user", id, "err", err)
		return out, errInternal()
	}
	return out, err
}

// keepAnAdmin refuses a change that would leave no admin who can sign in.
func keepAnAdmin(ctx context.Context, q *sqlc.Queries, u sqlc.User) error {
	if u.Role != authz.RoleAdmin {
		return nil
	}
	n, err := q.CountOtherAdmins(ctx, u.ID)
	if err != nil {
		return err
	}
	if n == 0 {
		return apiErr(http.StatusConflict, "last_admin")
	}
	return nil
}

// resellerFor checks the reseller chosen for a user. Only customers have one.
func resellerFor(ctx context.Context, q *sqlc.Queries, role, id string) (*uuid.UUID, error) {
	if id == "" || role != authz.RoleUser {
		return nil, nil
	}
	bad := apiErr(http.StatusUnprocessableEntity, "reseller_invalid")
	rid, err := uuid.Parse(id)
	if err != nil {
		return nil, bad
	}
	r, err := q.GetUserByID(ctx, rid)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (r.Role != authz.RoleReseller || r.Status != "active")) {
		return nil, bad
	} else if err != nil {
		return nil, err
	}
	return &rid, nil
}

func (s *Server) auditUser(ctx context.Context, action string, u sqlc.User, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["email"] = u.Email
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "user", TargetID: u.ID.String(), Metadata: meta})
}

func (s *Server) registerUsers() {
	tags := []string{"users"}

	type listOut struct {
		Body struct {
			Items []userBody `json:"items"`
		}
	}
	huma.Register(s.api, op("listUsers", http.MethodGet, "/api/v1/users", "List panel users: all for admins, their own customers for resellers", tags, false),
		func(ctx context.Context, _ *struct{}) (*listOut, error) {
			p, err := s.authorize(ctx, authz.UserList, authz.Resource{}, "user", "")
			if err != nil {
				return nil, err
			}
			var reseller *uuid.UUID
			if p.Role != authz.RoleAdmin {
				reseller = &p.UserID
			}
			rows, err := s.Q.ListUsers(ctx, reseller)
			if err != nil {
				return nil, errInternal()
			}
			o := &listOut{}
			o.Body.Items = make([]userBody, 0, len(rows))
			for _, r := range rows {
				b := toUserBody(r.User)
				b.Reseller, b.Accounts, b.Users, b.TwoFactor = r.ResellerName, r.Accounts, r.Users, r.TwoFactor
				if r.LastLogin.Unix() != 0 { // the epoch stands for never
					b.LastLogin = &r.LastLogin
				}
				o.Body.Items = append(o.Body.Items, b)
			}
			return o, nil
		})

	type createIn struct {
		Body struct {
			Email      string `json:"email" maxLength:"254"`
			Name       string `json:"name" maxLength:"100"`
			Role       string `json:"role,omitempty" maxLength:"16" doc:"admin, reseller or user (the default); resellers can only add users"`
			ResellerID string `json:"reseller_id,omitempty" maxLength:"36" doc:"The reseller who manages this user; admins only"`
			Locale     string `json:"locale,omitempty" maxLength:"2" doc:"Language of the invitation and the panel: en or hi"`
		}
	}
	create := op("createUser", http.MethodPost, "/api/v1/users", "Add a panel user and email them a link to choose a password", tags, false)
	create.DefaultStatus = http.StatusCreated
	huma.Register(s.api, create, func(ctx context.Context, in *createIn) (*userOut, error) {
		p, err := s.authorize(ctx, authz.UserInvite, authz.Resource{}, "user", "")
		if err != nil {
			return nil, err
		}
		role, parent := in.Body.Role, (*uuid.UUID)(nil)
		if role == "" {
			role = authz.RoleUser
		}
		if role != authz.RoleAdmin && role != authz.RoleReseller && role != authz.RoleUser {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_role")
		}
		if authz.Can(p, authz.UserAdmin, authz.Resource{}) {
			if parent, err = resellerFor(ctx, s.Q, role, in.Body.ResellerID); err != nil {
				if isAPIError(err) {
					return nil, err
				}
				return nil, errInternal()
			}
		} else {
			if role != authz.RoleUser || in.Body.ResellerID != "" {
				return nil, errForbidden()
			}
			parent = &p.UserID
		}
		if err := s.requireReauth(p); err != nil {
			return nil, err
		}
		email, err := validate.Email(in.Body.Email)
		if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_email")
		}
		name, err := validate.DisplayName(in.Body.Name)
		if err != nil {
			return nil, apiErr(http.StatusUnprocessableEntity, "invalid_name")
		}
		if err := s.limit(ctx, ratelimit.InvitesPerUser, p.UserID.String()); err != nil {
			return nil, err
		}
		u, err := s.Q.CreateUser(ctx, sqlc.CreateUserParams{Email: email, Name: name, Role: role, ParentID: parent})
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, apiErr(http.StatusConflict, "email_taken")
		} else if err != nil {
			return nil, errInternal()
		}
		if in.Body.Locale == "hi" {
			if err := s.Q.SetUserLocale(ctx, sqlc.SetUserLocaleParams{ID: u.ID, Locale: "hi"}); err != nil {
				return nil, errInternal()
			}
		}
		s.auditUser(ctx, "user.create", u, map[string]any{"role": role})
		// The user exists now; a lost email can be sent again from the list.
		if err := s.Jobs.EnqueueInvite(ctx, u.ID); err != nil {
			s.Log.Error("users.invite", "err", err)
		}
		return &userOut{Body: toUserBody(u)}, nil
	})

	type updateIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Name       string  `json:"name" maxLength:"100"`
			Role       *string `json:"role,omitempty" maxLength:"16" doc:"Admins only"`
			ResellerID *string `json:"reseller_id,omitempty" maxLength:"36" doc:"Admins only; empty for none"`
		}
	}
	huma.Register(s.api, op("updateUser", http.MethodPatch, "/api/v1/users/{id}", "Change a user's name, role or reseller", tags, false),
		func(ctx context.Context, in *updateIn) (*userOut, error) {
			var before sqlc.User
			u, err := s.changeUser(ctx, in.ID, in.Body.Role != nil, func(q *sqlc.Queries, p *reqctx.Principal, u sqlc.User) (sqlc.User, error) {
				before = u
				name, err := validate.DisplayName(in.Body.Name)
				if err != nil {
					return u, apiErr(http.StatusUnprocessableEntity, "invalid_name")
				}
				role, parent := u.Role, u.ParentID
				if in.Body.Role != nil || in.Body.ResellerID != nil {
					if !authz.Can(p, authz.UserAdmin, authz.Resource{}) {
						return u, errForbidden()
					}
					if in.Body.Role != nil {
						role = *in.Body.Role
					}
					if role != authz.RoleAdmin && role != authz.RoleReseller && role != authz.RoleUser {
						return u, apiErr(http.StatusUnprocessableEntity, "invalid_role")
					}
					if in.Body.ResellerID != nil {
						if *in.Body.ResellerID == u.ID.String() {
							return u, apiErr(http.StatusUnprocessableEntity, "reseller_invalid")
						}
						if parent, err = resellerFor(ctx, q, role, *in.Body.ResellerID); err != nil {
							return u, err
						}
					}
					if role != authz.RoleUser {
						parent = nil
					}
				}
				if role != u.Role {
					if err := keepAnAdmin(ctx, q, u); err != nil {
						return u, err
					}
					if u.Role == authz.RoleReseller {
						n, err := q.CountChildUsers(ctx, u.ID)
						if err != nil {
							return u, err
						}
						if n > 0 {
							return u, apiErr(http.StatusConflict, "user_has_users")
						}
					}
				}
				// Accounts leave the packages of a reseller who no longer
				// manages them.
				keep := parent
				if role == authz.RoleReseller {
					keep = &u.ID
				}
				if err := q.DetachResellerPackages(ctx, sqlc.DetachResellerPackagesParams{Owner: u.ID, Reseller: keep}); err != nil {
					return u, err
				}
				if u.Role == authz.RoleReseller && role != u.Role {
					if err := q.EndReselling(ctx, u.ID); err != nil {
						return u, err
					}
				}
				return q.UpdateUser(ctx, sqlc.UpdateUserParams{ID: u.ID, Name: name, Role: role, ParentID: parent})
			})
			if err != nil {
				return nil, err
			}
			if u.Role != before.Role {
				// Their open pages and cached sessions still have the old role.
				if err := s.Sessions.RevokeAllForUser(ctx, u.ID); err != nil {
					return nil, errInternal()
				}
			}
			s.auditUser(ctx, "user.update", u, map[string]any{"role": u.Role, "role_before": before.Role})
			return &userOut{Body: toUserBody(u)}, nil
		})

	action := func(id, path, summary string) huma.Operation {
		return op(id, http.MethodPost, "/api/v1/users/{id}/"+path, summary, tags, false)
	}
	huma.Register(s.api, action("disableUser", "disable", "Turn off a user's sign-in and end their sessions; their websites keep running"),
		func(ctx context.Context, in *userIDIn) (*userOut, error) {
			u, err := s.changeUser(ctx, in.ID, true, func(q *sqlc.Queries, _ *reqctx.Principal, u sqlc.User) (sqlc.User, error) {
				if err := keepAnAdmin(ctx, q, u); err != nil {
					return u, err
				}
				if err := q.InvalidatePasswordResetTokens(ctx, u.ID); err != nil {
					return u, err
				}
				return q.SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: u.ID, Status: "disabled"})
			})
			if err != nil {
				return nil, err
			}
			if err := s.Sessions.RevokeAllForUser(ctx, u.ID); err != nil {
				return nil, errInternal()
			}
			s.auditUser(ctx, "user.disable", u, nil)
			return &userOut{Body: toUserBody(u)}, nil
		})
	huma.Register(s.api, action("enableUser", "enable", "Turn a user's sign-in on again"),
		func(ctx context.Context, in *userIDIn) (*userOut, error) {
			u, err := s.changeUser(ctx, in.ID, true, func(q *sqlc.Queries, _ *reqctx.Principal, u sqlc.User) (sqlc.User, error) {
				return q.SetUserStatus(ctx, sqlc.SetUserStatusParams{ID: u.ID, Status: "active"})
			})
			if err != nil {
				return nil, err
			}
			s.auditUser(ctx, "user.enable", u, nil)
			return &userOut{Body: toUserBody(u)}, nil
		})
	huma.Register(s.api, action("inviteUser", "invite", "Email the link to choose a password again"),
		func(ctx context.Context, in *userIDIn) (*userOut, error) {
			u, err := s.changeUser(ctx, in.ID, false, func(q *sqlc.Queries, p *reqctx.Principal, u sqlc.User) (sqlc.User, error) {
				if userStatus(u) != "invited" {
					return u, apiErr(http.StatusConflict, "user_not_invited")
				}
				if err := s.limit(ctx, ratelimit.InvitesPerUser, p.UserID.String()); err != nil {
					return u, err
				}
				// Earlier links stop working.
				return u, q.InvalidatePasswordResetTokens(ctx, u.ID)
			})
			if err != nil {
				return nil, err
			}
			if err := s.Jobs.EnqueueInvite(ctx, u.ID); err != nil {
				return nil, errInternal()
			}
			s.auditUser(ctx, "user.invite", u, nil)
			return &userOut{Body: toUserBody(u)}, nil
		})
	huma.Register(s.api, action("resetUserTwoFactor", "reset-2fa", "Remove a user's authenticator app, passkeys and backup codes, for someone who lost them"),
		func(ctx context.Context, in *userIDIn) (*userOut, error) {
			u, err := s.changeUser(ctx, in.ID, true, func(q *sqlc.Queries, _ *reqctx.Principal, u sqlc.User) (sqlc.User, error) {
				return u, errors.Join(q.DeleteTOTP(ctx, u.ID), q.DeleteBackupCodes(ctx, u.ID), q.DeleteWebAuthnCredentialsOfUser(ctx, u.ID))
			})
			if err != nil {
				return nil, err
			}
			if err := s.Sessions.RevokeAllForUser(ctx, u.ID); err != nil {
				return nil, errInternal()
			}
			s.notify(ctx, u.ID, "security", "Two-step verification was reset", "An administrator removed your authenticator app and passkeys. Set them up again.", "/settings/security")
			s.auditUser(ctx, "user.2fa.reset", u, nil)
			return &userOut{Body: toUserBody(u)}, nil
		})

	type deleteIn struct {
		ID   uuid.UUID `path:"id"`
		Body struct {
			Confirm string `json:"confirm" maxLength:"254" doc:"Must equal the user's email"`
		}
	}
	huma.Register(s.api, op("deleteUser", http.MethodDelete, "/api/v1/users/{id}", "Delete a user who owns no hosting accounts and manages no users", tags, false),
		func(ctx context.Context, in *deleteIn) (*emptyOutput, error) {
			var sessions [][]byte
			u, err := s.changeUser(ctx, in.ID, true, func(q *sqlc.Queries, _ *reqctx.Principal, u sqlc.User) (sqlc.User, error) {
				if !strings.EqualFold(strings.TrimSpace(in.Body.Confirm), u.Email) {
					return u, apiErr(http.StatusUnprocessableEntity, "confirm_mismatch")
				}
				if err := keepAnAdmin(ctx, q, u); err != nil {
					return u, err
				}
				var err error
				if sessions, err = q.RevokeAllUserSessions(ctx, u.ID); err != nil {
					return u, err
				}
				err = q.DeleteUser(ctx, u.ID)
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "23503" { // still referenced
					if pgErr.TableName == "users" {
						return u, apiErr(http.StatusConflict, "user_has_users")
					}
					return u, apiErr(http.StatusConflict, "user_has_accounts")
				}
				return u, err
			})
			if err != nil {
				return nil, err
			}
			s.Sessions.Invalidate(ctx, sessions...)
			s.auditUser(ctx, "user.delete", u, map[string]any{"role": u.Role})
			return &emptyOutput{}, nil
		})
}
