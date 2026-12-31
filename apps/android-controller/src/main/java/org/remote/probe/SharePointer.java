package org.remote.probe;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.PixelFormat;
import android.hardware.display.DisplayManager;
import android.hardware.input.InputManager;
import android.os.Build;
import android.os.Handler;
import android.provider.Settings;
import android.util.DisplayMetrics;
import android.view.Display;
import android.view.Gravity;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;

// A fixed, short-lived, non-interactive ring. The viewer cannot supply
// text, images, sizes or code, read touches, or keep a window after revoke.
final class SharePointer extends View {
    private final WindowManager windows;
    private final Handler main;
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final float dp;
    private final Runnable expire = this::clear;
    private boolean shown;

    static boolean supported(Context context, int width, int height) {
        if (!Settings.canDrawOverlays(context)) return false;
        var display = context.getSystemService(DisplayManager.class).getDisplay(Display.DEFAULT_DISPLAY);
        if (display == null) return false;
        var real = new DisplayMetrics();
        display.getRealMetrics(real);
        // A single-app projection can be inset anywhere on the phone.
        // Never extrapolate that coordinate system onto other apps.
        return Build.VERSION.SDK_INT < 34 || (width == real.widthPixels && height == real.heightPixels);
    }

    private static Context overlayContext(Context context) {
        var display = context.getSystemService(DisplayManager.class).getDisplay(Display.DEFAULT_DISPLAY);
        return context.createDisplayContext(display).createWindowContext(
                WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY, null);
    }

    SharePointer(Context context, Handler handler) {
        super(overlayContext(context));
        windows = getContext().getSystemService(WindowManager.class);
        main = handler;
        dp = getResources().getDisplayMetrics().density;
        setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        setFocusable(false);
        setClickable(false);
    }

    void point(long coordinates) {
        var metrics = windows.getCurrentWindowMetrics();
        var bounds = metrics.getBounds();
        int x = (int) ((coordinates >>> 16) * (bounds.width() - 1) / 65535);
        int y = (int) ((coordinates & 65535) * (bounds.height() - 1) / 65535);
        var bars = metrics.getWindowInsets().getInsetsIgnoringVisibility(
                WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
        int radius = Math.round(25 * dp);
        if (x < bars.left + radius || y < bars.top + radius ||
                x + radius >= bounds.width() - bars.right || y + radius >= bounds.height() - bars.bottom) return;
        var p = new WindowManager.LayoutParams(radius * 2, radius * 2,
                WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
                WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE | WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE |
                WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN, PixelFormat.TRANSLUCENT);
        p.setTitle("Remote · 远端标注");
        p.setFitInsetsTypes(0);
        p.gravity = Gravity.TOP | Gravity.LEFT;
        p.x = x - radius;
        p.y = y - radius;
        p.alpha = 0.7f;
        if (Build.VERSION.SDK_INT >= 31) p.alpha = Math.min(p.alpha,
                getContext().getSystemService(InputManager.class).getMaximumObscuringOpacityForTouch() * 0.9f);
        if (shown) windows.updateViewLayout(this, p);
        else windows.addView(this, p);
        shown = true;
        main.removeCallbacks(expire);
        main.postDelayed(expire, 1500);
    }

    @Override protected void onDraw(Canvas canvas) {
        float x = getWidth() * 0.5f;
        float y = getHeight() * 0.5f;
        paint.setStyle(Paint.Style.STROKE);
        paint.setStrokeWidth(dp * 6);
        paint.setColor(0xffffffff);
        canvas.drawCircle(x, y, 15 * dp, paint);
        paint.setStrokeWidth(dp * 3);
        paint.setColor(0xffff3348);
        canvas.drawCircle(x, y, 15 * dp, paint);
        paint.setStyle(Paint.Style.FILL);
        canvas.drawCircle(x, y, 3 * dp, paint);
    }

    void clear() {
        main.removeCallbacks(expire);
        if (!shown) return;
        shown = false;
        try { windows.removeViewImmediate(this); }
        catch (IllegalArgumentException gone) { /* Window permission already revoked. */ }
    }
}
