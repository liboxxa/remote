package org.remote.probe;

import android.content.Context;
import android.content.res.ColorStateList;
import android.view.Gravity;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;

final class ConnectionProgress extends FrameLayout {
    private final TextView detail;

    ConnectionProgress(Context context, SessionAppearance appearance, Runnable cancel) {
        super(context);
        var panel = new LinearLayout(context);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setGravity(Gravity.CENTER);
        panel.setPadding(appearance.dp(24), appearance.dp(20), appearance.dp(24), appearance.dp(18));

        var spinner = new ProgressBar(context);
        spinner.setIndeterminateTintList(ColorStateList.valueOf(SessionAppearance.ACCENT));
        spinner.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        panel.addView(spinner, new LinearLayout.LayoutParams(appearance.dp(36), appearance.dp(36)));

        var title = appearance.label("正在连接", 21, SessionAppearance.INK, true);
        title.setAccessibilityHeading(true);
        title.setGravity(Gravity.CENTER);
        var titleLayout = new LinearLayout.LayoutParams(-1, -2);
        titleLayout.topMargin = appearance.dp(16);
        panel.addView(title, titleLayout);

        detail = appearance.label("", 13, SessionAppearance.MUTED, false);
        detail.setGravity(Gravity.CENTER);
        detail.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        var detailLayout = new LinearLayout.LayoutParams(-1, -2);
        detailLayout.topMargin = appearance.dp(8);
        panel.addView(detail, detailLayout);

        var stop = appearance.button("取消连接", false, false);
        stop.setOnClickListener(view -> cancel.run());
        var buttonLayout = new LinearLayout.LayoutParams(-2, appearance.dp(48));
        buttonLayout.topMargin = appearance.dp(18);
        panel.addView(stop, buttonLayout);

        int width = Math.min(appearance.dp(360), getResources().getDisplayMetrics().widthPixels);
        addView(panel, new LayoutParams(width, -2, Gravity.CENTER));
        setVisibility(GONE);
    }

    void show(String message) {
        detail.setText(message);
        setVisibility(VISIBLE);
    }

    void update(String message) {
        if (getVisibility() == VISIBLE) detail.setText(message);
    }
}
