package domain

import (
	"context"
	"errors"
)

var ErrInvalidCredentials = errors.New("invalid email or password")

// AuthClaims is the identity obtained from a verified access token.
type AuthClaims struct {
	UserID     int64
	CompanyID  int64
	Role       UserRole
	EmployeeID *int64
}

type authClaimsKey struct{}

func WithAuthClaims(ctx context.Context, claims AuthClaims) context.Context {
	return context.WithValue(ctx, authClaimsKey{}, claims)
}

func AuthClaimsFrom(ctx context.Context) (AuthClaims, bool) {
	claims, ok := ctx.Value(authClaimsKey{}).(AuthClaims)
	return claims, ok
}

// ManagerEmployee restricts an authenticated operation to its tenant and, for
// a manager, to the employee recorded in the verified token. Internal and
// local development callers have no claims and supply their own tenant ID.
func ManagerEmployee(ctx context.Context, companyID int64) (*int64, error) {
	claims, ok := AuthClaimsFrom(ctx)
	if !ok {
		return nil, nil
	}
	if claims.CompanyID != companyID {
		return nil, ErrForbidden
	}
	switch claims.Role {
	case RoleOwner:
		return nil, nil
	case RoleManager:
		if claims.EmployeeID != nil && *claims.EmployeeID > 0 {
			return claims.EmployeeID, nil
		}
	}
	return nil, ErrForbidden
}
