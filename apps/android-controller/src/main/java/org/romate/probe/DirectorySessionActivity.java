package org.romate.probe;

public final class DirectorySessionActivity extends ControllerActivity {
    static final String INVITATION = "org.romate.probe.DIRECTORY_INVITATION";
    static final String DEVICE_CODE = "org.romate.probe.DEVICE_CODE";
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
        String code = getIntent().getStringExtra(DEVICE_CODE);
        if (code != null && code.matches("[1-9][0-9]{8}") && identity.matches("[0-9a-f]{64}")) {
            var recent = getSharedPreferences(RECENT_DEVICES, MODE_PRIVATE);
            if (recent.contains(code) || recent.getAll().size() < 64) {
                recent.edit().putString(code, identity).apply();
            }
        }
    }
}
