package main

import "testing"

func TestSummarizeStatus(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"healthy", `{"online":true,"version":"v1","health":{"api":"healthy","wedged":false,"auto_reboots":0,"auto_reboots_exhausted":false,"golden_config":"applied"}}`,
			"online v1 api=healthy golden=applied"},
		{"one daemon start since boot", `{"online":true,"version":"v1","daemon_starts":1,"health":{"api":"healthy","wedged":false,"auto_reboots":0,"auto_reboots_exhausted":false,"golden_config":"applied"}}`,
			"online v1 api=healthy golden=applied"},
		{"daemon restarted since boot", `{"online":true,"version":"v1","daemon_starts":7,"health":{"api":"unreachable","detail":"http status 502","wedged":false,"auto_reboots":0,"auto_reboots_exhausted":false,"golden_config":"pending"}}`,
			`online v1 starts=7 api=unreachable golden=pending detail="http status 502"`},
		{"wedged mid-recovery", `{"online":true,"version":"v1","health":{"api":"degraded","detail":"http 200 with an empty body","wedged":true,"recovery":"app_restart","auto_reboots":1,"auto_reboots_exhausted":false,"golden_config":"pending"}}`,
			`online v1 api=degraded WEDGED recovery=app_restart auto_reboots=1 golden=pending detail="http 200 with an empty body"`},
		{"exhausted", `{"online":true,"version":"v1","health":{"api":"degraded","wedged":true,"recovery":"reboot","auto_reboots":2,"auto_reboots_exhausted":true,"golden_config":"pending"}}`,
			"online v1 api=degraded WEDGED recovery=reboot auto_reboots=2 EXHAUSTED golden=pending"},
		{"cloudserver fault on a healthy reader", `{"online":true,"version":"v1","health":{"api":"healthy","wedged":false,"auto_reboots":0,"auto_reboots_exhausted":false,"golden_config":"applied","cloudserver_fault":"cleanSession is false; golden is true"}}`,
			`online v1 api=healthy golden=applied cloudserver_fault="cleanSession is false; golden is true"`},
		{"reader error with no antenna", `{"online":true,"version":"v1","health":{"api":"healthy","golden_config":"applied","antenna_faults":[{"antenna":0,"code":"0316"}]}}`,
			`online v1 api=healthy golden=applied READER_ERROR="0316"`},
		{"antenna fault", `{"online":true,"version":"v1","health":{"api":"healthy","golden_config":"applied","antenna_faults":[{"antenna":3,"code":"0309","detail":"Reverse Power Too High"}],"power_reduced":[{"antenna":4,"requested_dbm":30,"applied_dbm":27}],"antenna_check_error":"reader busy"}}`,
			`online v1 api=healthy golden=applied ANTENNA_FAULT="antenna 3: 0309 Reverse Power Too High" power_reduced="antenna 4: 30 to 27 dBm" antenna_check_error="reader busy"`},
		{"session locked out", `{"online":true,"version":"v1","health":{"api":"healthy","golden_config":"applied","session":"locked_out","session_held_by":"127.0.0.1"}}`,
			"online v1 api=healthy golden=applied session=locked_out held_by=127.0.0.1"},
		{"planned offline", `{"online":false,"reason":"auto-recovery","version":"v1"}`,
			"offline (auto-recovery) v1"},
		{"operator reboot", `{"online":false,"reason":"reboot","version":"v1"}`,
			"offline (reboot) v1"},
		{"operator shutdown", `{"online":false,"reason":"shutdown","version":"v1"}`,
			"offline (shutdown) v1"},
		{"last will", `{"online":false}`, "offline"},
		{"older daemon without health", `{"online":true,"version":"v0"}`, "online v0"},
		{"not json", `garbage`, "unparseable: garbage"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := summarizeStatus([]byte(c.in)); got != c.want {
				t.Errorf("summarizeStatus =\n  %s\nwant\n  %s", got, c.want)
			}
		})
	}
}
