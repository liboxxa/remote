package org.remote.probe;

public final class DirectorySessionActivity extends ControllerActivity {
    static final String INVITATION = "org.remote.probe.DIRECTORY_INVITATION";
    static final String DEVICE_CODE = "org.remote.probe.DEVICE_CODE";
    static final String VISIT_KEY = "org.remote.probe.VISIT_KEY";
    static final String RECENT_DEVICES = "recent-windows-v1";

    @Override
    protected String takeStartupInvitation() {
        var launch = getIntent();
        String invitation = launch.getStringExtra(INVITATION);
        launch.removeExtra(INVITATION);
        return invitation;
    }

    @Override
    protected void disconnectByUser() {
        super.disconnectByUser();
        finish();
    }

    @Override
    protected void verifiedWindows(String identity) {
        if (!identity.matches("[0-9a-f]{64}")) return;
        String key = getIntent().getStringExtra(VISIT_KEY);
        if (key != null && key.length() <= 384) {
            var visits = getSharedPreferences("visited-windows-v1", MODE_PRIVATE);
            if (visits.contains(key) || visits.getAll().size() < 128)
                visits.edit().putLong(key, System.currentTimeMillis()).apply();
        }
        String code = getIntent().getStringExtra(DEVICE_CODE);
        if (code != null && code.matches("[1-9][0-9]{8}")) {
            var recent = getSharedPreferences(RECENT_DEVICES, MODE_PRIVATE);
            if (recent.contains(code) || recent.getAll().size() < 64) {
                recent.edit().putString(code, identity).apply();
            }
        }
    }
}
