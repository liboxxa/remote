package org.remote.probe;

import android.graphics.Canvas;
import android.graphics.ColorFilter;
import android.graphics.LinearGradient;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.PixelFormat;
import android.graphics.RectF;
import android.graphics.Shader;
import android.graphics.drawable.Drawable;

// Vector artwork is local. Device tiles never capture or cache remote pixels.
final class RemoteArt extends Drawable {
    enum Icon { DEVICES, ASSIST, SETTINGS, KEYBOARD, DESKTOP, WINDOWS, CONTROLS, ROTATE, SOUND, FULL, EXIT, CLOSE }
    private final Icon icon;
    private final int size;
    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);

    RemoteArt(Icon icon, int color, int size) {
        this.icon = icon;
        this.size = size;
        paint.setColor(color);
        paint.setStyle(Paint.Style.STROKE);
        paint.setStrokeJoin(Paint.Join.ROUND);
        paint.setStrokeCap(Paint.Cap.ROUND);
        paint.setStrokeWidth(1.7f);
    }

    @Override public int getIntrinsicHeight() { return size; }
    @Override public int getIntrinsicWidth() { return size; }
    @Override public void setAlpha(int alpha) { paint.setAlpha(alpha); }
    @Override public void setColorFilter(ColorFilter filter) { paint.setColorFilter(filter); }
    @Override public int getOpacity() { return PixelFormat.TRANSLUCENT; }

    @Override public void draw(Canvas c) {
        c.save();
        c.translate(getBounds().left, getBounds().top);
        c.scale(getBounds().width() / 24f, getBounds().height() / 24f);
        switch (icon) {
            case DEVICES -> {
                c.drawRoundRect(2, 4, 19, 17, 1.5f, 1.5f, paint);
                c.drawLine(6, 20, 12, 20, paint);
                paint.setStyle(Paint.Style.FILL);
                int ink = paint.getColor();
                paint.setColor(0xffffffff);
                c.drawRect(14, 9, 23, 20, paint);
                paint.setColor(ink);
                paint.setStyle(Paint.Style.STROKE);
                c.drawRoundRect(15, 10, 22, 21, 1, 1, paint);
            }
            case ASSIST -> {
                c.drawRoundRect(2, 11, 12, 20, 2, 2, paint);
                c.drawRoundRect(12, 4, 22, 13, 2, 2, paint);
                c.drawLine(3, 7, 6, 4, paint);
                c.drawLine(6, 4, 9, 4, paint);
                c.drawLine(21, 17, 18, 20, paint);
                c.drawLine(18, 20, 15, 20, paint);
            }
            case SETTINGS -> {
                c.drawCircle(12, 12, 3.5f, paint);
                c.drawCircle(12, 12, 8, paint);
                for (int i = 0; i < 8; i++) {
                    c.drawLine(12, 2, 12, 4, paint);
                    c.rotate(45, 12, 12);
                }
            }
            case KEYBOARD -> {
                c.drawRoundRect(1.5f, 4, 22.5f, 20, 2, 2, paint);
                for (int x = 5; x < 21; x += 3.5f) {
                    c.drawPoint(x, 8, paint);
                    c.drawPoint(x, 12, paint);
                }
                c.drawLine(7, 16, 17, 16, paint);
            }
            case DESKTOP -> {
                c.drawRoundRect(2, 4, 22, 17, 2, 2, paint);
                c.drawLine(12, 17, 12, 20, paint);
                c.drawLine(8, 20, 16, 20, paint);
                c.drawLine(6, 8, 6, 10, paint);
            }
            case WINDOWS -> {
                c.drawRoundRect(2, 3, 22, 21, 2, 2, paint);
                c.drawLine(2, 11, 22, 11, paint);
                c.drawLine(10, 11, 10, 20, paint);
                c.drawLine(15, 3, 15, 11, paint);
            }
            case CONTROLS -> {
                c.drawRoundRect(2, 3, 22, 10, 3.5f, 3.5f, paint);
                c.drawRoundRect(2, 14, 22, 21, 3.5f, 3.5f, paint);
                c.drawCircle(6, 6.5f, 1, paint);
                c.drawCircle(18, 17.5f, 1, paint);
            }
            case ROTATE -> {
                c.drawRoundRect(3, 3, 13, 19, 2, 2, paint);
                c.drawLine(16, 21, 21, 21, paint);
                c.drawLine(21, 21, 21, 12, paint);
                c.drawLine(16, 4, 21, 9, paint);
                c.drawLine(21, 9, 21, 5, paint);
                c.drawLine(21, 9, 17, 9, paint);
            }
            case SOUND -> {
                var p = new Path();
                p.moveTo(2, 9); p.lineTo(6, 9); p.lineTo(12, 4); p.lineTo(12, 20);
                p.lineTo(6, 15); p.lineTo(2, 15); p.close();
                c.drawPath(p, paint);
                c.drawArc(10, 7, 17, 17, -55, 110, false, paint);
                c.drawArc(8, 3, 22, 21, -55, 110, false, paint);
            }
            case FULL -> {
                for (int i = 0; i < 4; i++) {
                    c.drawLine(3, 3, 9, 3, paint);
                    c.drawLine(3, 3, 3, 9, paint);
                    c.drawLine(3, 3, 9, 9, paint);
                    c.rotate(90, 12, 12);
                }
            }
            case EXIT -> {
                c.drawRoundRect(3, 3, 14, 21, 1, 1, paint);
                c.drawLine(9, 12, 22, 12, paint);
                c.drawLine(18, 8, 22, 12, paint);
                c.drawLine(18, 16, 22, 12, paint);
            }
            case CLOSE -> {
                c.drawLine(5, 5, 19, 19, paint);
                c.drawLine(5, 19, 19, 5, paint);
            }
        }
        c.restore();
    }

    static final class Wallpaper extends Drawable {
        private final Path outline = new Path();
        private final Path[] waves = {new Path(), new Path(), new Path()};
        private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        private final float radius;
        private final LinearGradient[] bands = {
            new LinearGradient(0, 0, 640, 220, 0xffa0e2ff, 0xff274ba4, Shader.TileMode.CLAMP),
            new LinearGradient(160, 0, 450, 250, new int[]{0xffe2f7ff, 0xff236cf5, 0xff0d369b}, null, Shader.TileMode.CLAMP),
            new LinearGradient(300, 10, 610, 200, new int[]{0xff1dc3ff, 0xff75ecff, 0xff1c78e4, 0xff102e99}, null, Shader.TileMode.CLAMP),
            new LinearGradient(420, 60, 390, 250, 0xff3ca0ff, 0xff101a66, Shader.TileMode.CLAMP)};

        Wallpaper(float radius) {
            this.radius = radius;
            waves[0].moveTo(-25, 330);
            waves[0].cubicTo(55, 70, 134, -46, 322, 30);
            waves[0].cubicTo(436, 77, 530, 18, 710, -62);
            waves[1].moveTo(0, 260);
            waves[1].cubicTo(170, 90, 290, 325, 435, 92);
            waves[1].cubicTo(504, -22, 584, -24, 658, 76);
            waves[2].moveTo(-42, 178);
            waves[2].cubicTo(100, 80, 329, 380, 675, 75);
            for (Path wave : waves) {
                wave.lineTo(710, 340); wave.lineTo(-50, 340); wave.close();
            }
        }

        @Override protected void onBoundsChange(android.graphics.Rect bounds) {
            outline.reset();
            outline.addRoundRect(new RectF(bounds), radius, radius, Path.Direction.CW);
        }

        @Override public void draw(Canvas c) {
            c.save();
            c.clipPath(outline);
            c.translate(getBounds().left, getBounds().top);
            c.scale(getBounds().width()/640f, getBounds().height()/250f);
            paint.setShader(bands[0]);
            c.drawRect(0, 0, 640, 250, paint);
            for (int i = 0; i < waves.length; i++) {
                paint.setShader(bands[i + 1]);
                c.drawPath(waves[i], paint);
            }
            c.restore();
        }

        @Override public void setAlpha(int alpha) { paint.setAlpha(alpha); }
        @Override public void setColorFilter(ColorFilter filter) { paint.setColorFilter(filter); }
        @Override public int getOpacity() { return PixelFormat.TRANSLUCENT; }
    }
}
