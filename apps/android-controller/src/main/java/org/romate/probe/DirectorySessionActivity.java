package org.romate.probe;

public final class DirectorySessionActivity extends ControllerActivity {
    static final String INVITATION = "org.romate.probe.DIRECTORY_INVITATION";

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
}
