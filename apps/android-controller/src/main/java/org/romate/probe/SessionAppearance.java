package org.romate.probe;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.RadialGradient;
import android.graphics.Shader;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.view.View;
import android.widget.Button;
import android.widget.TextView;

final class SessionAppearance {
    static final int INK = 0xffeff6ff;
    static final int MUTED = 0xffa9bdd1;
    static final int CYAN = 0xff8fe5f3;
    static final int DARK = 0xff092126;

    private static final int BORDER = 0x556b93ac;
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
        var result = new GradientDrawable(GradientDrawable.Orientation.TL_BR,
                new int[] { 0xd9243b51, 0xe4142538 });
        result.setCornerRadius(dp(24));
        result.setStroke(dp(1), BORDER);
        return result;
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
        int fill = primary ? CYAN : danger ? 0x694e2937 : 0x5061839e;
        int text = primary ? DARK : danger ? 0xffffc4cb : INK;
        int pressed = primary ? 0xffbbf3fa : danger ? 0xba653647 : 0x8061839e;
        var states = new StateListDrawable();
        states.addState(new int[] { -android.R.attr.state_enabled }, shape(0x402E475b, BORDER, 14));
        states.addState(new int[] { android.R.attr.state_pressed }, shape(pressed, CYAN, 14));
        states.addState(new int[] { android.R.attr.state_focused }, shape(fill, CYAN, 14));
        states.addState(new int[0], shape(fill, primary ? 0 : BORDER, 14));
        result.setBackground(states);
        result.setTextColor(text);
        if (primary) {
            result.setTextColor(new android.content.res.ColorStateList(
                    new int[][] { { -android.R.attr.state_enabled }, {} },
                    new int[] { MUTED, text }));
        }
        return result;
    }

    View backdrop() {
        return new Backdrop(context);
    }

    private static final class Backdrop extends View {
        private final Paint base = new Paint();
        private final Paint light = new Paint();
        private final Paint shadow = new Paint();

        Backdrop(Context context) {
            super(context);
            setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);
        }

        @Override
        protected void onSizeChanged(int width, int height, int oldWidth, int oldHeight) {
            if (width == 0 || height == 0) {
                return;
            }
            base.setShader(new LinearGradient(0, 0, width, height,
                    new int[] { 0xff111f35, 0xff090f1c, 0xff101b2c },
                    null, Shader.TileMode.CLAMP));
            light.setShader(new RadialGradient(width * 0.9f, height * 0.12f, width * 0.9f,
                    0x7d2b7086, 0x002b7086, Shader.TileMode.CLAMP));
            shadow.setShader(new RadialGradient(width * 0.04f, height * 0.74f, width * 1.15f,
                    0x89514776, 0x00514776, Shader.TileMode.CLAMP));
        }

        @Override
        protected void onDraw(Canvas canvas) {
            canvas.drawPaint(base);
            canvas.drawPaint(light);
            canvas.drawPaint(shadow);
        }
    }
}
