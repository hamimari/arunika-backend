package services

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The pack push is silent: data only, so nothing shows on a child's screen.
func TestPpPackTopicMessageIsDataOnly(t *testing.T) {
	db, _ := setupMockDB(t)
	svc := NewNotificationService(db)
	bodies := fakeFCM(t, svc, http.StatusOK)

	require.NoError(t, svc.SendDataToTopic(ppPackTopic, map[string]string{"link_type": "pp", "target": "pack", "version": "5"}))
	require.Len(t, *bodies, 1)
	message := (*bodies)[0]["message"].(map[string]interface{})
	assert.Equal(t, "pp_pack", message["topic"])
	assert.NotContains(t, message, "notification")
	assert.Equal(t, map[string]interface{}{"priority": "normal"}, message["android"])
	assert.Equal(t, map[string]interface{}{"link_type": "pp", "target": "pack", "version": "5"}, message["data"])
}
