//go:build integration

package storage_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/trakrf/platform/backend/internal/testutil"
)

// The handheld Inventory screen classifies every scanned EPC through these
// lookups, so a location tag has to resolve however its value was typed.
func TestLookupByTag_LocationTagResolvesHoweverItWasTyped(t *testing.T) {
	ctx := context.Background()

	cases := []struct{ name, registered, scanned string }{
		{"registered short, scanned full", "10023", "000000000000000000010023"},
		{"registered full, scanned short", "000000000000000000010023", "10023"},
		{"first significant digit is a letter", "ABC10023", "0000000000000000ABC10023"},
		{"registered lowercase without zeros", "abc10023", "0000000000000000ABC10023"},
		{"registered with separators", "ab:c1 00-23", "0000000000000000ABC10023"},
		{"scanned lowercase", "ABC10023", "0000000000000000abc10023"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, cleanup := testutil.SetupTestDB(t)
			defer cleanup()
			pool := store.Pool().(*pgxpool.Pool)
			orgID := testutil.CreateTestAccount(t, pool)
			locID := seedLocation(t, pool, orgID, "LOC-DOCK3", "Dock 3")
			_, err := store.AddTagToLocation(ctx, orgID, locID, rfidReq(tc.registered))
			require.NoError(t, err)

			batch, err := store.LookupByTagValues(ctx, orgID, "rfid", []string{tc.scanned})
			require.NoError(t, err)
			if assert.Contains(t, batch, tc.scanned, "batch lookup, keyed by the scanned value") {
				assert.Equal(t, "location", batch[tc.scanned].EntityType)
				assert.Equal(t, locID, batch[tc.scanned].EntityID)
			}

			single, err := store.LookupByTagValue(ctx, orgID, "rfid", tc.scanned)
			require.NoError(t, err)
			if assert.NotNil(t, single, "single lookup") {
				assert.Equal(t, "location", single.EntityType)
				assert.Equal(t, locID, single.EntityID)
			}
		})
	}
}

func TestLookupByTag_KeepsDistinctValuesApart(t *testing.T) {
	ctx := context.Background()
	store, cleanup := testutil.SetupTestDB(t)
	defer cleanup()
	pool := store.Pool().(*pgxpool.Pool)
	orgID := testutil.CreateTestAccount(t, pool)
	barcode := seedLocation(t, pool, orgID, "LOC-A", "Barcode label")
	lower := seedLocation(t, pool, orgID, "LOC-B", "Lowercase EPC")
	upper := seedLocation(t, pool, orgID, "LOC-C", "Uppercase EPC")
	lowerLast := seedLocation(t, pool, orgID, "LOC-D", "Lowercase EPC, added last")
	for _, tag := range []struct {
		locID int
		value string
	}{{barcode, "LOC-12"}, {lower, "abc1"}, {upper, "ABC1"}, {upper, "DEF2"}, {lowerLast, "def2"}} {
		_, err := store.AddTagToLocation(ctx, orgID, tag.locID, rfidReq(tag.value))
		require.NoError(t, err)
	}

	cases := []struct {
		name, scanned string
		want          int // 0 = nothing
	}{
		{"non-hex barcode still resolves", "LOC-12", barcode},
		{"hex value is not matched to a barcode's hex characters", "C12", 0},
		{"separators alone match nothing", "--", 0},
		{"all zeros match nothing", "0000", 0},
		{"same spelling wins when added last", "00ABC1", upper},
		{"same spelling wins when added first", "00DEF2", upper},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			batch, err := store.LookupByTagValues(ctx, orgID, "rfid", []string{tc.scanned})
			require.NoError(t, err)
			single, err := store.LookupByTagValue(ctx, orgID, "rfid", tc.scanned)
			require.NoError(t, err)
			if tc.want == 0 {
				assert.Empty(t, batch)
				assert.Nil(t, single)
				return
			}
			require.Contains(t, batch, tc.scanned)
			assert.Equal(t, tc.want, batch[tc.scanned].EntityID)
			require.NotNil(t, single)
			assert.Equal(t, tc.want, single.EntityID)
		})
	}
}

// Two spellings of one tag can both be stored. The Scan screen uses the batch
// lookup and the forms' conflict check the single one, so they must agree.
func TestLookupByTag_BatchAndSingleAgreeOnDuplicateSpellings(t *testing.T) {
	ctx := context.Background()

	for _, spellings := range [][]string{
		{"ab:c1", "AB-C1", "a b c 1"}, // none is the scanned spelling
		{"ABC1", "0ABC1", "ab:c1"},    // two differ from it by leading zeros only
	} {
		t.Run(spellings[0], func(t *testing.T) {
			store, cleanup := testutil.SetupTestDB(t)
			defer cleanup()
			pool := store.Pool().(*pgxpool.Pool)
			orgID := testutil.CreateTestAccount(t, pool)
			for _, value := range spellings {
				locID := seedLocation(t, pool, orgID, "LOC-"+value, "Location "+value)
				_, err := store.AddTagToLocation(ctx, orgID, locID, rfidReq(value))
				require.NoError(t, err)
			}

			batch, err := store.LookupByTagValues(ctx, orgID, "rfid", []string{"ABC1"})
			require.NoError(t, err)
			require.Contains(t, batch, "ABC1")
			single, err := store.LookupByTagValue(ctx, orgID, "rfid", "ABC1")
			require.NoError(t, err)
			require.NotNil(t, single)
			assert.Equal(t, single.EntityID, batch["ABC1"].EntityID)
		})
	}
}
