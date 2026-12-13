package consts

import "testing"

// Every app pushes can be sent to has the name its users know, which is not what it is stored as, and an app that is
// none of them is named as it is stored
func TestPushAppsHaveNames(t *testing.T) {
	for _, app := range PushApps {
		if name := app.Name(); name == "" || name == string(app) {
			t.Errorf("%q has the name %q, want the name its users know", app, name)
		}
	}
	if name := PushApp("newapp").Name(); name != "newapp" {
		t.Errorf("an app with no name is %q, want it as it is stored", name)
	}
}
