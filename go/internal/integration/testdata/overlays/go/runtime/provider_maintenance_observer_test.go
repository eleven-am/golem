package runtime

import (
	"context"
	"testing"

	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
)

func TestOpenRoutesProviderMaintenanceFailuresToTheConfiguredObserver(t *testing.T) {
	recorder := &queryPlanObservationRecorder{}
	_, config := p8RuntimeDatabaseConfig(t)
	config.Observer = recorder
	app, err := Open(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	if got := (*providerhandle.Database)(app.databaseHandle).MaintenanceObserverForTest(); got != recorder {
		t.Fatalf("provider maintenance observer=%#v, want the application's configured observer", got)
	}
}
