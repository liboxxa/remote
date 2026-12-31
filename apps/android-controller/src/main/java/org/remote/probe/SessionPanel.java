package org.remote.probe;

import android.content.Context;
import android.content.res.ColorStateList;
import android.graphics.drawable.StateListDrawable;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import static org.remote.probe.RemoteArt.Icon;

// Keep the remote desktop behind the menu, with separate native hit targets.
// Closing the menu never forwards the dismissal tap to the remote host.
final class SessionPanel extends FrameLayout {
    private static final int CANVAS = 0xff1d2432, TILE = 0xff2b3446, RAIL = 0xff10151e;
    private static final int WHITE = 0xfff7faff, BLUE = 0xff83b6ff, QUIET = 0xffaab5ca;
    private final SessionAppearance ui;
    private final ScrollView scroll;
    private final LinearLayout card, rail;
    private final TextView subtitle;

    SessionPanel(Context context, SessionAppearance ui, Runnable close) {
        super(context);
        this.ui = ui;
        setVisibility(GONE);
        setBackgroundColor(0x58000000);
        setOnClickListener(v -> close.run());
        var sheet = new LinearLayout(context);
        sheet.setClickable(true);
        sheet.setBackgroundColor(CANVAS);
        int width = Math.min(dp(428), getResources().getDisplayMetrics().widthPixels);
        addView(sheet, new LayoutParams(width, -1, Gravity.END));
        scroll = new ScrollView(context);
        scroll.setFillViewport(true);
        sheet.addView(scroll, new LinearLayout.LayoutParams(0, -1, 1));
        card = new LinearLayout(context);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(dp(10), dp(14), dp(10), dp(16));
        scroll.addView(card, new ScrollView.LayoutParams(-1, -2));
        var railScroll = new ScrollView(context);
        railScroll.setBackgroundColor(RAIL);
        sheet.addView(railScroll, new LinearLayout.LayoutParams(dp(62), -1));
        rail = new LinearLayout(context);
        rail.setOrientation(LinearLayout.VERTICAL);
        rail.setPadding(dp(3), dp(6), dp(3), dp(8));
        railScroll.addView(rail, new ScrollView.LayoutParams(-1, -2));
        var dismiss = ui.button("关闭设置", false, false);
        dismiss.setOnClickListener(v -> close.run());
        rail(dismiss, Icon.CLOSE);
        var title = ui.label("控制中心", 19, WHITE, true);
        title.setAccessibilityHeading(true);
        card.addView(title);
        subtitle = ui.label("正在接收画面", 12, QUIET, false);
        subtitle.setPadding(0, dp(4), 0, dp(6));
        card.addView(subtitle);
    }

    private int dp(int n) { return ui.dp(n); }

    void open(boolean open) {
        if (open && getVisibility() != VISIBLE) scroll.scrollTo(0, 0);
        setVisibility(open ? VISIBLE : GONE);
    }

    void status(String value) {
        if (!value.contentEquals(subtitle.getText())) subtitle.setText(value);
    }

    Button handle() {
        var button = ui.button("操作", false, false);
        style(button, 0xe0151b25, WHITE, Icon.CONTROLS);
        button.setContentDescription("会话设置");
        return button;
    }

    private void style(Button button, int fill, int tint, Icon icon) {
        button.setMinWidth(0);
        button.setMinimumWidth(0);
        button.setPadding(dp(2), dp(3), dp(2), dp(3));
        button.setMaxLines(2);
        button.setAutoSizeTextTypeUniformWithConfiguration(10, icon == null ? 14 : 12, 1, TypedValue.COMPLEX_UNIT_SP);
        var background = new StateListDrawable();
        background.addState(new int[]{android.R.attr.state_pressed}, ui.shape(0xff3b5278, 0, 9));
        background.addState(new int[]{android.R.attr.state_focused}, ui.shape(fill, BLUE, 9));
        background.addState(new int[0], ui.shape(fill, 0, 9));
        button.setBackground(background);
        button.setTextColor(new ColorStateList(new int[][]{{-android.R.attr.state_enabled}, {}}, new int[]{QUIET, tint}));
        if (icon != null) {
            button.setCompoundDrawablesWithIntrinsicBounds(null, new RemoteArt(icon, tint, dp(21)), null, null);
            button.setCompoundDrawablePadding(dp(5));
        }
    }

    void rail(Button button, Icon icon) {
        style(button, RAIL, WHITE, icon);
        rail.addView(button, new LinearLayout.LayoutParams(-1, dp(72)));
    }

    private LinearLayout row() {
        var line = new LinearLayout(getContext());
        var space = new LinearLayout.LayoutParams(-1, -2);
        space.topMargin = dp(5);
        card.addView(line, space);
        return line;
    }

    private void cell(LinearLayout line, Button button, Icon icon, int tint) {
        style(button, TILE, tint, icon);
        var size = new LinearLayout.LayoutParams(0, dp(icon != null ? 72 : 48), 1);
        size.setMargins(dp(2), 0, dp(2), 0);
        line.addView(button, size);
    }

    void quick(Button exit, Button rotate, Button fullscreen, Button audio) {
        var line = row();
        cell(line, exit, Icon.EXIT, 0xffff9598);
        cell(line, rotate, Icon.ROTATE, WHITE);
        cell(line, fullscreen, Icon.FULL, WHITE);
        cell(line, audio, Icon.SOUND, WHITE);
    }

    TextView section(String text) {
        var label = ui.label(text, 13, QUIET, true);
        label.setPadding(dp(3), dp(16), 0, dp(2));
        label.setAccessibilityHeading(true);
        card.addView(label);
        return label;
    }

    void buttons(Button... actions) {
        var line = row();
        for (Button button : actions) cell(line, button, null, WHITE);
    }
}
