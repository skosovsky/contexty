package main

import (
	"testing"

	"github.com/skosovsky/contexty"
	"github.com/skosovsky/contexty/internal/storetest"
)

func TestSummaryCAS(t *testing.T) {
	// Arrange. Both clients use the same in-memory store.
	store := contexty.NewMemoryConversationStateStore()
	// Act and assert the same contract as the isolated database clients.
	storetest.SummaryCAS(t, store, store)
}
