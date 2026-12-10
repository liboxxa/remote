package org.romate.probe;

import android.content.Context;
import android.content.res.ColorStateList;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.view.View;
import android.view.Window;
import android.view.WindowInsetsController;
import android.widget.Button;
import android.widget.EditText;
import android.widget.TextView;

final class SessionAppearance {
    static final int INK = 0xff182233;
    static final int MUTED = 0xff505c6c;
    static final int ACCENT = 0xff2357be;
    static final int ACCENT_SURFACE = 0xffe8effb;
    static final int BORDER = 0xffd9e0e8;
    static final int SURFACE = 0xffffffff;
    private static final int FIELD_BORDER = 0xffbbc8d6;
    private static final int CANVAS = 0xfff2f4f7;
    private final Context context;

    SessionAppearance(Context context) {
        this.context = context;
    }

    int dp(int value) {
        return Math.round(value * context.getResources().getDisplayMetrics().density);
    }

    TextView label(String text, int size, int color, boolean bold) {
        var label = new TextView(context);
        label.setText(text);
        label.setTextSize(size);
        label.setTextColor(color);
        if (bold) {
            label.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        }
        return label;
    }

    GradientDrawable shape(int color, int border, int radius) {
        var result = new GradientDrawable();
        result.setColor(color);
        result.setCornerRadius(dp(radius));
        if (border != 0) {
            result.setStroke(dp(1), border);
        }
        return result;
    }

    GradientDrawable glass() {
        return shape(0xfaffffff, BORDER, 14);
    }

    void field(EditText field) {
        field.setTextColor(INK);
        field.setHintTextColor(MUTED);
        field.setPadding(dp(12), dp(8), dp(12), dp(8));
        field.setBackground(shape(SURFACE, FIELD_BORDER, 8));
        field.setOnFocusChangeListener((view, focused) ->
                view.setBackground(shape(SURFACE, focused ? ACCENT : FIELD_BORDER, 8)));
    }

    void lightBars(Window window) {
        var bars = window.getInsetsController();
        if (bars != null) {
            int light = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                    | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
            bars.setSystemBarsAppearance(light, light);
        }
    }

    Button button(String title, boolean primary, boolean danger) {
        var result = new Button(context);
        result.setText(title);
        result.setAllCaps(false);
        result.setTextSize(14);
        result.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        result.setMinHeight(dp(48));
        result.setMinimumHeight(dp(48));
        result.setMinWidth(dp(64));
        result.setPadding(dp(12), 0, dp(12), 0);
        result.setStateListAnimator(null);
        result.setBackgroundTintList(null);
        int fill = primary ? ACCENT : SURFACE;
        int text = primary ? SURFACE : INK;
        int pressed = primary ? 0xff1746a5 : ACCENT_SURFACE;
        int border = danger ? 0xff8696aa : FIELD_BORDER;
        var states = new StateListDrawable();
        states.addState(new int[] { -android.R.attr.state_enabled }, shape(CANVAS, BORDER, 8));
        states.addState(new int[] { android.R.attr.state_pressed }, shape(pressed, ACCENT, 8));
        states.addState(new int[] { android.R.attr.state_focused }, shape(fill, ACCENT, 8));
        states.addState(new int[0], shape(fill, primary ? 0 : border, 8));
        result.setBackground(states);
        result.setTextColor(new ColorStateList(new int[][] { { -android.R.attr.state_enabled }, {} },
                new int[] { MUTED, text }));
        return result;
    }

    View backdrop() {
        var backdrop = new View(context);
        backdrop.setBackgroundColor(CANVAS);
        backdrop.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        return backdrop;
    }
}
