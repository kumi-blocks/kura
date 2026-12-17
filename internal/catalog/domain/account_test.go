package domain

import (
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestAccountStatusTransitions(t *testing.T) {
	cases := []struct {
		from, to AccountStatus
		allowed  bool
	}{
		{AccountStatusActive, AccountStatusBlocked, true},
		{AccountStatusBlocked, AccountStatusActive, true},
		{AccountStatusActive, AccountStatusClosed, true},
		{AccountStatusBlocked, AccountStatusClosed, true},
		{AccountStatusClosed, AccountStatusActive, false},
		{AccountStatusClosed, AccountStatusBlocked, false},
		{AccountStatusClosed, AccountStatusClosed, false},
	}
	for _, tc := range cases {
		to := tc.to
		_, _, err := Account{Status: tc.from}.ApplyChanges(AccountChanges{Status: &to})
		if tc.allowed != (err == nil) {
			t.Errorf("%s -> %s: err = %v", tc.from, tc.to, err)
		}
		if err != nil && !errs.HasCode(err, ErrInvalidAccountStatusTransition) {
			t.Errorf("%s -> %s: code = %v", tc.from, tc.to, err)
		}
	}
}

func TestApplyChangesReportsWhetherSomethingChanged(t *testing.T) {
	account := Account{Name: "a", Status: AccountStatusActive, Metadata: map[string]string{"k": "v"}}
	same, name, status := "a", "b", AccountStatusActive
	cases := map[string]struct {
		changes AccountChanges
		want    bool
	}{
		"same name":      {AccountChanges{Name: &same}, false},
		"same status":    {AccountChanges{Status: &status}, false},
		"same metadata":  {AccountChanges{Metadata: map[string]string{"k": "v"}}, false},
		"new name":       {AccountChanges{Name: &name}, true},
		"new metadata":   {AccountChanges{Metadata: map[string]string{"k": "w"}}, true},
		"empty metadata": {AccountChanges{Metadata: map[string]string{}}, true},
	}
	for label, tc := range cases {
		_, changed, err := account.ApplyChanges(tc.changes)
		if err != nil || changed != tc.want {
			t.Errorf("%s: changed = %v, err = %v", label, changed, err)
		}
	}
}

func TestClosedAccountCanStillBeRenamed(t *testing.T) {
	name := "renamed"
	updated, changed, err := Account{Name: "a", Status: AccountStatusClosed}.ApplyChanges(AccountChanges{Name: &name})
	if err != nil || !changed || updated.Name != name {
		t.Fatalf("updated = %+v, changed = %v, err = %v", updated, changed, err)
	}
}

func TestHolderLinkCountsAsAChange(t *testing.T) {
	current, other := ids.NewV7(), ids.NewV7()
	linked := Account{Name: "a", Status: AccountStatusActive, HolderID: &current}
	cases := map[string]struct {
		account Account
		holder  ids.UUID
		want    bool
	}{
		"first link":  {Account{Name: "a", Status: AccountStatusActive}, current, true},
		"same holder": {linked, current, false},
		"new holder":  {linked, other, true},
	}
	for label, tc := range cases {
		holder := tc.holder
		updated, changed, err := tc.account.ApplyChanges(AccountChanges{HolderID: &holder})
		if err != nil || changed != tc.want || *updated.HolderID != tc.holder {
			t.Errorf("%s: holder = %v, changed = %v, err = %v", label, updated.HolderID, changed, err)
		}
	}
}
