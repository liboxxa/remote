package org.romate.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.hardware.input.InputManager;
import android.text.InputFilter;
import android.util.SparseIntArray;
import android.view.InputDevice;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.widget.ArrayAdapter;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.SeekBar;
import android.widget.Spinner;
import android.widget.TextView;
import android.widget.Toast;

import java.util.Arrays;
import java.util.function.Consumer;

// Explicitly enabled per connection. A pad owns no host access. Every change
// goes through the same generation, permission and input queue as the WebView.
final class ControlPad extends View implements InputManager.InputDeviceListener {
    private static final int STICK = -1, OUTSIDE = -2;
    private static final String[] SLOTS = {"方案一 · WASD", "方案二 · 方向键", "方案三 · 办公"};
    private final Activity owner;
    private final SharedPreferences pref;
    private final SessionAppearance ui;
    private final Consumer<int[]> send;
    private final Paint brush = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final SparseIntArray fingers = new SparseIntArray();
    private final InputManager devices;
    private KeyLayout layout;
    private int slot, directions, hardwareButtons, hardwareDirections, hat, analog, triggers, device = -1;
    private int[] last = {};
    private boolean enabled, allowed, editing, hardwareEnabled;
    private int editTarget, editPointer = -1;
    private float grabX, grabY, centerX, centerY, dx, dy;
    private boolean moved;
    private AlertDialog dialog;
    private final RectF done = new RectF(), add = new RectF();

    ControlPad(Activity owner, SessionAppearance ui, Consumer<int[]> send) {
        super(owner);
        this.owner = owner;
        this.ui = ui;
        this.send = send;
        pref = owner.getSharedPreferences("key-layout-v1", Context.MODE_PRIVATE);
        devices = owner.getSystemService(InputManager.class);
        load(pref.getInt("slot", 0));
        setVisibility(GONE);
        setContentDescription("按键映射 · 虚拟摇杆与按键");
    }

    private void load(int next) {
        release();
        slot = next >= 0 && next < SLOTS.length ? next : 0;
        try { layout = KeyLayout.read(pref.getString("pad-" + slot, "")); }
        catch (IllegalArgumentException invalid) { layout = KeyLayout.defaults(slot); }
        invalidate();
    }

    private void save() {
        pref.edit().putInt("slot", slot).putString("pad-" + slot, layout.share()).apply();
        invalidate();
    }

    @Override protected void onAttachedToWindow() {
        super.onAttachedToWindow();
        if (devices != null) devices.registerInputDeviceListener(this, null);
    }

    @Override protected void onDetachedFromWindow() {
        if (devices != null) devices.unregisterInputDeviceListener(this);
        reset();
        super.onDetachedFromWindow();
    }

    @Override public void onInputDeviceAdded(int id) {}
    @Override public void onInputDeviceChanged(int id) { if (device == id) release(); }
    @Override public void onInputDeviceRemoved(int id) { if (device == id) release(); }

    void reset() {
        allowed = enabled = editing = hardwareEnabled = false;
        release();
        if (dialog != null) dialog.dismiss();
        setVisibility(GONE);
    }

    void available(boolean value) {
        allowed = value;
        if (!value) release();
        setVisibility(value && (enabled || editing) ? VISIBLE : GONE);
    }

    void release() {
        editPointer = device = -1;
        fingers.clear();
        hardwareButtons = directions = hardwareDirections = analog = hat = triggers = 0;
        dx = dy = 0;
        if (last.length != 0) {
            last = new int[0];
            send.accept(last);
        }
        invalidate();
    }

    private int downButtons() {
        int state = hardwareButtons | triggers;
        for (int i = 0; i < fingers.size(); i++)
            if (fingers.valueAt(i) >= 0) state |= 1 << fingers.valueAt(i);
        return state;
    }

    private void publish() {
        if (!allowed || editing || !enabled) return;
        int[] next = layout.held(directions | hardwareDirections | analog | hat, downButtons());
        if (!Arrays.equals(last, next)) {
            last = next;
            send.accept(next);
        }
        invalidate();
    }

    private boolean gamepad(InputDevice device) {
        return enabled && hardwareEnabled && !editing && allowed && hasWindowFocus() && device != null &&
                (device.supportsSource(InputDevice.SOURCE_GAMEPAD) || device.supportsSource(InputDevice.SOURCE_JOYSTICK)) &&
                (this.device < 0 || this.device == device.getId());
    }

    boolean button(KeyEvent event) {
        if (!gamepad(event.getDevice()) || event.getAction() == KeyEvent.ACTION_MULTIPLE) return false;
        int code = event.getKeyCode();
        int direction = switch (code) {
            case KeyEvent.KEYCODE_DPAD_UP -> 1;
            case KeyEvent.KEYCODE_DPAD_LEFT -> 2;
            case KeyEvent.KEYCODE_DPAD_DOWN -> 4;
            case KeyEvent.KEYCODE_DPAD_RIGHT -> 8;
            default -> 0;
        };
        int index = switch (code) {
            case KeyEvent.KEYCODE_BUTTON_A -> 0;
            case KeyEvent.KEYCODE_BUTTON_B -> 1;
            case KeyEvent.KEYCODE_BUTTON_X -> 2;
            case KeyEvent.KEYCODE_BUTTON_Y -> 3;
            case KeyEvent.KEYCODE_BUTTON_L1 -> 4;
            case KeyEvent.KEYCODE_BUTTON_R1 -> 5;
            case KeyEvent.KEYCODE_BUTTON_L2 -> 6;
            case KeyEvent.KEYCODE_BUTTON_R2 -> 7;
            case KeyEvent.KEYCODE_BUTTON_SELECT -> 8;
            case KeyEvent.KEYCODE_BUTTON_START -> 9;
            case KeyEvent.KEYCODE_BUTTON_THUMBL -> 10;
            case KeyEvent.KEYCODE_BUTTON_THUMBR -> 11;
            default -> -1;
        };
        if (direction == 0 && index < 0) return false;
        if (event.getRepeatCount() > 0 && event.getAction() == KeyEvent.ACTION_DOWN) return true;
        device = event.getDeviceId();
        boolean down = event.getAction() == KeyEvent.ACTION_DOWN && !event.isCanceled();
        if (direction != 0) hardwareDirections = down ? hardwareDirections | direction : hardwareDirections & ~direction;
        else hardwareButtons = down ? hardwareButtons | (1 << index) : hardwareButtons & ~(1 << index);
        publish();
        return true;
    }

    boolean joystick(MotionEvent event) {
        if (!event.isFromSource(InputDevice.SOURCE_JOYSTICK) || !gamepad(event.getDevice())) return false;
        if (event.getActionMasked() == MotionEvent.ACTION_CANCEL) { release(); return true; }
        if (event.getActionMasked() != MotionEvent.ACTION_MOVE) return false;
        device = event.getDeviceId();
        analog = KeyLayout.directions(event.getAxisValue(MotionEvent.AXIS_X), event.getAxisValue(MotionEvent.AXIS_Y), analog);
        hat = KeyLayout.directions(event.getAxisValue(MotionEvent.AXIS_HAT_X), event.getAxisValue(MotionEvent.AXIS_HAT_Y), hat);
        triggers = (event.getAxisValue(MotionEvent.AXIS_LTRIGGER) > .5 ? 64 : 0)
                | (event.getAxisValue(MotionEvent.AXIS_RTRIGGER) > .5 ? 128 : 0);
        publish();
        return true;
    }

    private int dp(int n) { return ui.dp(n); }
    private float radius() {
        return Math.max(dp(16), Math.min(dp(31), Math.min(getWidth(), getHeight()) * .068f) * layout.scale / 100f);
    }
    private float stickSize() { return Math.min(radius() * 2.7f, Math.min(getWidth(), getHeight()) * .22f); }
    private float x(int percent, float radius) { return clamp(getWidth() * percent / 100f, radius + 2, getWidth() - radius - 2); }
    private float y(int percent, float radius) { return clamp(getHeight() * percent / 100f, radius + 2, getHeight() - radius - 2); }
    private static float clamp(float n, float min, float max) { return Math.max(min, Math.min(max, n)); }
    private static int percent(float n, int size) { return Math.round(clamp(n * 100 / Math.max(1, size), 0, 100)); }

    private int hit(float x, float y) {
        float size = radius();
        for (int i = layout.keys.size() - 1; i >= 0; --i) {
            var key = layout.keys.get(i);
            if (Math.hypot(x - x(key.x, size), y - y(key.y, size)) <= size) return i;
        }
        float r = stickSize();
        if (layout.stick && (Math.hypot(x - x(layout.x, r), y - y(layout.y, r)) <= r ||
                layout.free && !editing && x < getWidth() * .46 && y > getHeight() * .48)) return STICK;
        return OUTSIDE;
    }

    private void updateStick(float x, float y) {
        double distance = Math.max(stickSize() * .77, Math.hypot(x - centerX, y - centerY));
        dx = (float) ((x - centerX) / distance);
        dy = (float) ((y - centerY) / distance);
        directions = KeyLayout.directions(dx, dy, directions);
    }

    @Override public boolean onTouchEvent(MotionEvent event) {
        if (!allowed || (!enabled && !editing)) return false;
        int action = event.getActionMasked(), index = event.getActionIndex(), id = event.getPointerId(index);
        float px = event.getX(index), py = event.getY(index);
        if (action == MotionEvent.ACTION_CANCEL) { release(); return true; }
        if (editing) {
            if (action == MotionEvent.ACTION_DOWN) {
                editPointer = id;
                editTarget = hit(px, py);
                moved = false;
                grabX = px; grabY = py;
            } else if (action == MotionEvent.ACTION_MOVE && editPointer >= 0) {
                int i = event.findPointerIndex(editPointer);
                if (i < 0 || editTarget == OUTSIDE) return true;
                float mx = event.getX(i), my = event.getY(i);
                if (!moved && Math.hypot(mx - grabX, my - grabY) < dp(6)) return true;
                moved = true;
                int tx = percent(mx, getWidth()), ty = percent(my, getHeight());
                if (editTarget == STICK) { layout.x = tx; layout.y = ty; }
                else { var key = layout.keys.get(editTarget); key.x = tx; key.y = ty; }
                invalidate();
            } else if (action == MotionEvent.ACTION_UP && editPointer == id) {
                editPointer = -1;
                if (moved) save();
                else if (done.contains(px, py)) { save(); finishEdit(); }
                else if (add.contains(px, py)) configureKey(-1);
                else if (editTarget >= 0) configureKey(editTarget);
                else if (editTarget == STICK) adjust();
            }
            return true;
        }
        if (action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_POINTER_DOWN) {
            int target = hit(px, py);
            if (target == OUTSIDE) return action != MotionEvent.ACTION_DOWN;
            if (target == STICK) {
                if (fingers.indexOfValue(STICK) >= 0) return true;
                centerX = layout.free ? px : x(layout.x, stickSize());
                centerY = layout.free ? py : y(layout.y, stickSize());
                updateStick(px, py);
            }
            fingers.put(id, target);
        } else if (action == MotionEvent.ACTION_MOVE) {
            int pos = fingers.indexOfValue(STICK);
            if (pos < 0) return true;
            int i = event.findPointerIndex(fingers.keyAt(pos));
            if (i >= 0) updateStick(event.getX(i), event.getY(i));
        } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_POINTER_UP) {
            if (fingers.get(id, OUTSIDE) == STICK) { directions = 0; dx = dy = 0; }
            fingers.delete(id);
        }
        publish();
        return true;
    }

    @Override protected void onSizeChanged(int w, int h, int oldW, int oldH) {
        release();
        int mid = w / 2;
        add.set(mid - dp(103), dp(8), mid, dp(50));
        done.set(mid + dp(5), dp(8), mid + dp(76), dp(50));
    }

    private void circle(Canvas c, float x, float y, float r, int alpha, boolean down) {
        brush.setStyle(Paint.Style.FILL);
        brush.setColor(down ? 0xff3076ef : 0xff0b1932);
        brush.setAlpha(alpha);
        c.drawCircle(x, y, r, brush);
        brush.setStrokeWidth(dp(2));
        brush.setStyle(Paint.Style.STROKE);
        brush.setColor(0xffe6f1ff);
        brush.setAlpha(Math.min(255, alpha + 22));
        c.drawCircle(x, y, r - dp(1), brush);
        brush.setStyle(Paint.Style.FILL);
    }

    private void label(Canvas c, String text, float x, float y, float width, float size) {
        brush.setTextSize(size);
        float measure = brush.measureText(text);
        if (measure > width) brush.setTextSize(size * width / measure);
        brush.setColor(0xffffffff);
        brush.setTextAlign(Paint.Align.CENTER);
        c.drawText(text, x, y - (brush.ascent() + brush.descent()) * .5f, brush);
    }

    @Override protected void onDraw(Canvas c) {
        if (editing) c.drawColor(0x6e081128);
        int alpha = editing ? 230 : layout.alpha * 255 / 100;
        if (layout.stick) {
            float r = stickSize();
            boolean held = fingers.indexOfValue(STICK) >= 0;
            float cx = held ? centerX : x(layout.x, r), cy = held ? centerY : y(layout.y, r);
            circle(c, cx, cy, r, layout.free && !editing && !held ? 75 : alpha, false);
            label(c, layout.arrows ? "↑" : "W", cx, cy - r * .72f, r / 2, dp(14));
            label(c, layout.arrows ? "←" : "A", cx - r * .72f, cy, r / 2, dp(14));
            label(c, layout.arrows ? "↓" : "S", cx, cy + r * .72f, r / 2, dp(14));
            label(c, layout.arrows ? "→" : "D", cx + r * .72f, cy, r / 2, dp(14));
            circle(c, cx + dx * r * .55f, cy + dy * r * .55f, r * .34f, 235, held);
        }
        float r = radius();
        int pressed = downButtons();
        for (int i = 0; i < layout.keys.size(); i++) {
            var key = layout.keys.get(i);
            float cx = x(key.x, r), cy = y(key.y, r);
            circle(c, cx, cy, r, alpha, (pressed & (1 << i)) != 0);
            boolean showButton = hardwareEnabled || editing;
            label(c, key.label(), cx, cy - (showButton ? r * .17f : 0), r * 1.68f, r * .62f);
            if (showButton) label(c, KeyLayout.BUTTONS[i], cx, cy + r * .46f, r * 1.4f, r * .38f);
        }
        if (editing) {
            for (RectF rect : new RectF[]{add, done}) {
                brush.setColor(rect == done ? 0xff2369ed : 0xff152542);
                c.drawRoundRect(rect, dp(12), dp(12), brush);
                label(c, rect == add ? "＋ 添加按键" : "完成", rect.centerX(), rect.centerY(), rect.width() - dp(12), dp(14));
            }
        }
    }

    boolean finishEdit() {
        if (!editing) return false;
        editing = false;
        release();
        invalidate();
        return true;
    }

    boolean editing() { return editing && allowed; }

    private void show(AlertDialog.Builder builder) {
        var next = builder.create();
        dialog = next;
        next.setOnDismissListener(ignore -> { if (dialog == next) dialog = null; });
        next.show();
    }

    private LinearLayout group() {
        var content = new LinearLayout(owner);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setPadding(dp(22), dp(8), dp(22), dp(4));
        return content;
    }

    private ScrollView scroll(View content) {
        var viewport = new ScrollView(owner);
        viewport.addView(content);
        return viewport;
    }

    void open() {
        release();
        if (!allowed || !owner.hasWindowFocus()) return;
        String[] actions = { enabled ? "关闭按键映射" : "启用按键映射", "编辑按键布局", "切换方案", "摇杆与外观",
                hardwareEnabled ? "关闭手柄映射" : "启用手柄映射", "分享方案", "导入方案", "恢复默认布局" };
        show(new AlertDialog.Builder(owner).setTitle("按键映射 · 方案" + (slot + 1))
                .setItems(actions, (d, choice) -> {
                    if (!allowed) return;
                    switch (choice) {
                        case 0 -> { enabled = !enabled; hardwareEnabled &= enabled; }
                        case 1 -> {
                            enabled = editing = true;
                            Toast.makeText(owner, "拖动调整位置，轻点更换按键。编辑中不会发送操作。", Toast.LENGTH_SHORT).show();
                        }
                        case 2 -> show(new AlertDialog.Builder(owner).setTitle("选择布局")
                                .setSingleChoiceItems(SLOTS, slot, (which, i) -> { load(i); save(); which.dismiss(); }));
                        case 3 -> adjust();
                        case 4 -> { hardwareEnabled = !hardwareEnabled; if (hardwareEnabled) enabled = true; }
                        case 5 -> share();
                        case 6 -> read();
                        case 7 -> show(new AlertDialog.Builder(owner).setTitle("恢复当前方案的默认布局？")
                                .setPositiveButton("恢复", (which, i) -> { layout = KeyLayout.defaults(slot); save(); })
                                .setNegativeButton("取消", null));
                    }
                    available(allowed);
                }).setNegativeButton("关闭", null));
    }

    private CheckBox option(LinearLayout group, String label, boolean initial) {
        var check = new CheckBox(owner);
        check.setText(label);
        check.setChecked(initial);
        group.addView(check);
        return check;
    }

    private SeekBar range(LinearLayout group, String name, int min, int max, int value) {
        var label = new TextView(owner);
        group.addView(label);
        var bar = new SeekBar(owner);
        bar.setMin(min); bar.setMax(max);
        bar.setContentDescription(name);
        label.setText(name + "  " + value + "%");
        bar.setOnSeekBarChangeListener(new SeekBar.OnSeekBarChangeListener() {
            public void onProgressChanged(SeekBar slider, int n, boolean user) { label.setText(name + "  " + n + "%"); }
            public void onStartTrackingTouch(SeekBar slider) {}
            public void onStopTrackingTouch(SeekBar slider) {}
        });
        bar.setProgress(value);
        group.addView(bar);
        return bar;
    }

    private void adjust() {
        var content = group();
        var stick = option(content, "显示虚拟摇杆", layout.stick);
        var arrows = option(content, "方向键代替 WASD", layout.arrows);
        var free = option(content, "自由摇杆（左下区域按下即定位）", layout.free);
        var size = range(content, "大小", 70, 150, layout.scale);
        var alpha = range(content, "不透明度", 20, 100, layout.alpha);
        show(new AlertDialog.Builder(owner).setTitle("摇杆与外观").setView(scroll(content))
                .setPositiveButton("应用", (d, choice) -> {
                    layout.stick = stick.isChecked(); layout.free = free.isChecked(); layout.arrows = arrows.isChecked();
                    layout.alpha = alpha.getProgress(); layout.scale = size.getProgress();
                    save();
                }).setNegativeButton("取消", null));
    }

    private void configureKey(int index) {
        if (index < 0 && layout.keys.size() >= KeyLayout.MAX) {
            Toast.makeText(owner, "最多放置 12 个按键。", Toast.LENGTH_SHORT).show();
            return;
        }
        var current = index < 0 ? new KeyLayout.Button(32, 0, 50, 50) : layout.keys.get(index);
        var group = group();
        var spinner = new Spinner(owner);
        var codes = KeyLayout.KEYS.keySet().stream().mapToInt(Integer::intValue).toArray();
        var names = KeyLayout.KEYS.values().toArray(new String[0]);
        spinner.setAdapter(new ArrayAdapter<>(owner, android.R.layout.simple_spinner_dropdown_item, names));
        for (int i = 0; i < codes.length; i++) if (current.key == codes[i]) spinner.setSelection(i);
        group.addView(spinner);
        var ctrl = option(group, "Ctrl", (current.modifiers & KeyLayout.CTRL) != 0);
        var alt = option(group, "Alt", (current.modifiers & KeyLayout.ALT) != 0);
        var shift = option(group, "Shift", (current.modifiers & KeyLayout.SHIFT) != 0);
        var builder = new AlertDialog.Builder(owner).setTitle("按键 · 手柄 " + KeyLayout.BUTTONS[index < 0 ? layout.keys.size() : index])
                .setView(scroll(group)).setPositiveButton("确定", (d, action) -> {
                    current.key = codes[spinner.getSelectedItemPosition()];
                    current.modifiers = (ctrl.isChecked() ? KeyLayout.CTRL : 0) | (alt.isChecked() ? KeyLayout.ALT : 0)
                            | (shift.isChecked() ? KeyLayout.SHIFT : 0);
                    if (index < 0) layout.keys.add(current);
                    save();
                }).setNegativeButton("取消", null);
        if (index >= 0) builder.setNeutralButton("删除", (d, action) -> { layout.keys.remove(index); save(); });
        show(builder);
    }

    private void share() {
        var text = new TextView(owner);
        text.setTextIsSelectable(true);
        text.setText(layout.share());
        text.setPadding(dp(22), dp(15), dp(22), dp(12));
        show(new AlertDialog.Builder(owner).setTitle("长按复制 Romate 方案码").setView(text).setPositiveButton("关闭", null));
    }

    private void read() {
        var text = new EditText(owner);
        text.setSingleLine(true);
        text.setHint("粘贴 RK1- 开头的方案码");
        ui.field(text);
        text.setFilters(new InputFilter[]{new InputFilter.LengthFilter(88)});
        text.setImportantForAutofill(IMPORTANT_FOR_AUTOFILL_NO);
        text.setSaveEnabled(false);
        var container = group(); container.addView(text);
        show(new AlertDialog.Builder(owner).setTitle("替换当前方案").setView(container)
                .setPositiveButton("导入", (d, action) -> {
                    try {
                        KeyLayout parsed = KeyLayout.read(text.getText().toString().trim());
                        release(); layout = parsed; save();
                        Toast.makeText(owner, "已导入 " + layout.keys.size() + " 个按键。", Toast.LENGTH_SHORT).show();
                    } catch (IllegalArgumentException invalid) {
                        Toast.makeText(owner, "方案码格式或校验不正确。", Toast.LENGTH_SHORT).show();
                    }
                }).setNegativeButton("取消", null));
    }
}
