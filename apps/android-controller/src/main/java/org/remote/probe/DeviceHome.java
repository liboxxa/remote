package org.remote.probe;

import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Typeface;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;

import static org.remote.probe.SessionAppearance.*;

final class DeviceHome {
    interface Actions {
        void connect(EditText id, EditText secret, boolean approval);
        void open(Device device);
        void more(View anchor, Device device);
        void wake(Device device);
        void secure(boolean secure);
    }

    record Device(String id, String code, String original, String name, String key, boolean online, boolean known) { }

    private final Context context;
    private final SessionAppearance ui;
    private final Actions actions;
    private final ScrollView scroll;
    private final LinearLayout content, rows, devicePage, assistPage, detailPage;
    private final Button mine, help, filter;
    private final TextView heading;
    private final EditText partner, secret, quick;
    private final SharedPreferences stars, visits;
    private final List<Device> devices = new ArrayList<>();
    private boolean favoritesOnly;
    private String opened;
    private static final int TAB = 0xff455160;

    DeviceHome(Context context, SessionAppearance ui, Actions actions, ScrollView scroll, LinearLayout container,
               LinearLayout nav, Button settings) {
        this.context = context;
        this.ui = ui;
        this.actions = actions;
        this.scroll = scroll;
        stars = context.getSharedPreferences("favorite-devices-v1", Context.MODE_PRIVATE);
        visits = context.getSharedPreferences("visited-windows-v1", Context.MODE_PRIVATE);

        mine = plain("我的设备", 12, () -> select(false));
        help = plain("远程协助", 12, () -> select(true));
        nav.setBackgroundColor(0xfff9fbfd);
        nav.setPadding(0, dp(4), 0, dp(4));
        nav.addView(mine, new LinearLayout.LayoutParams(0, dp(58), 1));
        nav.addView(help, new LinearLayout.LayoutParams(0, dp(58), 1));
        nav.addView(settings, new LinearLayout.LayoutParams(0, dp(58), 1));
        styleTab(settings, RemoteArt.Icon.SETTINGS, false);

        content = column();
        container.addView(content, new LinearLayout.LayoutParams(-1, -2));
        var header = new LinearLayout(context);
        header.setGravity(Gravity.CENTER_VERTICAL);
        heading = ui.label("可控设备", 22, INK, true);
        heading.setTypeface(Typeface.DEFAULT_BOLD);
        heading.setAccessibilityHeading(true);
        heading.setSingleLine();
        heading.setEllipsize(TextUtils.TruncateAt.END);
        header.addView(heading, new LinearLayout.LayoutParams(0, -2, 1));
        filter = plain("全部设备", 13, this::filters);
        filter.setBackground(ui.shape(0xffe4eaf0, 0, 20));
        header.addView(filter, new LinearLayout.LayoutParams(-2, dp(40)));
        content.addView(header, new LinearLayout.LayoutParams(-1, dp(56)));

        devicePage = column();
        content.addView(devicePage);
        var find = new LinearLayout(context);
        find.setGravity(Gravity.CENTER_VERTICAL);
        quick = input(false, SURFACE);
        quick.setImeOptions(EditorInfo.IME_ACTION_GO);
        quick.setOnEditorActionListener((v, action, event) -> {
            if (action != EditorInfo.IME_ACTION_GO) return false;
            actions.connect(quick, null, false);
            return true;
        });
        find.addView(quick, new LinearLayout.LayoutParams(0, dp(48), 1));
        var connect = ui.button("连接", true, false);
        connect.setOnClickListener(v -> actions.connect(quick, null, false));
        var size = new LinearLayout.LayoutParams(dp(74), dp(48));
        size.leftMargin = dp(9);
        find.addView(connect, size);
        devicePage.addView(find, space(8));
        rows = column();
        devicePage.addView(rows, space(7));

        assistPage = column();
        assistPage.setBackground(ui.shape(SURFACE, 0, 10));
        assistPage.setPadding(dp(20), dp(18), dp(20), dp(10));
        content.addView(assistPage, space(8));
        assistPage.addView(ui.label("远控伙伴设备", 18, INK, true));
        assistPage.addView(ui.label("输入验证码，或请对方确认连接。", 13, MUTED, false), space(6));
        var idLabel = new LinearLayout(context);
        idLabel.setGravity(Gravity.CENTER_VERTICAL);
        idLabel.addView(ui.label("伙伴的设备 ID", 14, INK, false), new LinearLayout.LayoutParams(0, -2, 1));
        var recent = plain("最近连接", 13, this::recent);
        recent.setTextColor(ACCENT);
        recent.setPadding(dp(8), 0, 0, 0);
        idLabel.addView(recent, new LinearLayout.LayoutParams(-2, dp(44)));
        assistPage.addView(idLabel, space(3));
        partner = input(false, CANVAS);
        partner.setImeOptions(EditorInfo.IME_ACTION_NEXT);
        assistPage.addView(partner, new LinearLayout.LayoutParams(-1, dp(48)));
        assistPage.addView(ui.label("伙伴的设备验证码", 14, INK, false), space(16));
        secret = input(true, CANVAS);
        secret.addTextChangedListener(new android.text.TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) { }
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) {
                actions.secure(s.length() != 0);
            }
            @Override public void afterTextChanged(android.text.Editable s) { }
        });
        secret.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        var secretSize = space(10);
        secretSize.height = dp(48);
        assistPage.addView(secret, secretSize);
        var start = ui.button("开始远控", true, false);
        start.setOnClickListener(v -> actions.connect(partner, secret, false));
        secret.setOnEditorActionListener((v, action, event) -> {
            if (action != EditorInfo.IME_ACTION_GO) return false;
            start.performClick();
            return true;
        });
        assistPage.addView(start, space(18));
        var request = plain("不使用验证码，申请连接", 14, () -> {
            secret.getText().clear();
            actions.connect(partner, null, true);
        });
        request.setTextColor(ACCENT);
        assistPage.addView(request, space(3));
        var watch = plain("使用一次性邀请观看", 14, () ->
                context.startActivity(new android.content.Intent(context, ControllerActivity.class)));
        watch.setTextColor(ACCENT);
        assistPage.addView(watch, space(3));
        if (ShareTransport.available(context)) {
            var share = ui.button("共享本机屏幕", false, false);
            share.setOnClickListener(v -> context.startActivity(new android.content.Intent(context, ShareActivity.class)));
            assistPage.addView(share, space(18));
        }
        detailPage = column();
        content.addView(detailPage, space(8));
        select(false);
    }

    private int dp(int n) { return ui.dp(n); }

    private LinearLayout.LayoutParams space(int top) {
        var area = new LinearLayout.LayoutParams(-1, -2);
        area.topMargin = dp(top);
        return area;
    }

    private LinearLayout column() {
        var column = new LinearLayout(context);
        column.setOrientation(LinearLayout.VERTICAL);
        return column;
    }

    private Button plain(String text, int size, Runnable action) {
        var button = ui.button(text, false, false);
        button.setTextSize(size);
        button.setMinWidth(0);
        button.setMinimumWidth(0);
        button.setBackgroundResource(android.R.drawable.list_selector_background);
        button.setOnClickListener(v -> action.run());
        return button;
    }

    private void styleTab(Button tab, RemoteArt.Icon icon, boolean selected) {
        int color = selected ? ACCENT : TAB;
        tab.setSelected(selected);
        tab.setBackgroundResource(android.R.drawable.list_selector_background);
        tab.setPadding(0, dp(5), 0, dp(2));
        tab.setTextColor(color);
        tab.setTextSize(12);
        tab.setMinWidth(0);
        tab.setMinimumWidth(0);
        tab.setCompoundDrawablesWithIntrinsicBounds(null, new RemoteArt(icon, color, dp(22)), null, null);
        tab.setCompoundDrawablePadding(dp(3));
    }

    private EditText input(boolean password, int fill) {
        var field = new EditText(context);
        field.setHint(password ? "输入验证码或固定密码" : "设备 ID 或邀请链接");
        field.setSingleLine();
        field.setTextSize(14);
        field.setSaveEnabled(false);
        field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(password ? 128 : 64)});
        field.setInputType(InputType.TYPE_CLASS_TEXT | (password ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_VARIATION_URI));
        ui.field(field);
        field.setBackground(ui.shape(fill, 0, 8));
        field.setOnFocusChangeListener((v, active) -> v.setBackground(ui.shape(fill, active ? ACCENT : 0, 8)));
        return field;
    }

    void visible(boolean show) {
        content.setVisibility(show ? View.VISIBLE : View.GONE);
        mine.setVisibility(show ? View.VISIBLE : View.GONE);
        help.setVisibility(show ? View.VISIBLE : View.GONE);
        if (!show) {
            clearSecret();
            actions.secure(false);
        } else select(false);
    }

    void invite(String code) {
        select(true);
        clearSecret();
        partner.setText(code);
    }

    void clearSecret() {
        if (secret.length() > 0) secret.getText().clear();
    }

    boolean back() {
        if (content.getVisibility() != View.VISIBLE || (opened == null && assistPage.getVisibility() != View.VISIBLE)) return false;
        select(false);
        return true;
    }

    private void select(boolean assist) {
        if (!assist) clearSecret();
        opened = null;
        heading.setText(assist ? "远程协助" : "可控设备");
        filter.setVisibility(assist ? View.GONE : View.VISIBLE);
        devicePage.setVisibility(assist ? View.GONE : View.VISIBLE);
        assistPage.setVisibility(assist ? View.VISIBLE : View.GONE);
        detailPage.setVisibility(View.GONE);
        styleTab(mine, RemoteArt.Icon.DEVICES, !assist);
        styleTab(help, RemoteArt.Icon.ASSIST, assist);
        scroll.scrollTo(0, 0);
    }

    private void filters() {
        new AlertDialog.Builder(context).setTitle("显示设备")
                .setSingleChoiceItems(new String[]{"全部设备", "收藏设备"}, favoritesOnly ? 1 : 0, (dialog, which) -> {
                    favoritesOnly = which == 1;
                    filter.setText(favoritesOnly ? "收藏设备" : "全部设备");
                    dialog.dismiss();
                    drawList();
                }).show();
    }

    void update(List<Device> entries) {
        devices.clear();
        devices.addAll(entries);
        devices.sort(Comparator.comparingLong((Device device) -> visits.getLong(device.key(), 0)).reversed());
        drawList();
        if (opened == null) return;
        for (Device device : devices) {
            if (device.key().equals(opened)) { detail(device); return; }
        }
        select(false);
    }

    private void recent() {
        var recent = new ArrayList<>(devices);
        recent.removeIf(device -> !visits.contains(device.key()) && device.known());
        if (recent.isEmpty()) {
            new AlertDialog.Builder(context).setMessage("暂无最近连接的设备。").setPositiveButton("知道了", null).show();
            return;
        }
        var names = new String[recent.size()];
        for (int i = 0; i < recent.size(); i++) {
            var d = recent.get(i);
            names[i] = d.name() + "   " + d.code();
        }
        new AlertDialog.Builder(context).setTitle("最近连接").setItems(names, (dialog, which) -> {
            clearSecret();
            partner.setText(recent.get(which).code());
        }).show();
    }

    boolean favorite(String key) { return stars.getBoolean(key, false); }

    void toggleFavorite(String key) {
        if (favorite(key)) stars.edit().remove(key).apply();
        else if (stars.getAll().size() < 128) stars.edit().putBoolean(key, true).apply();
        else {
            android.widget.Toast.makeText(context, "最多收藏 128 台设备", android.widget.Toast.LENGTH_SHORT).show();
            return;
        }
        drawList();
        if (opened != null) for (Device device : devices) if (device.key().equals(opened)) detail(device);
    }

    void remove(String key) {
        stars.edit().remove(key).apply();
        visits.edit().remove(key).apply();
    }

    private void drawList() {
        rows.removeAllViews();
        for (int group = 0; group < 3; group++) {
            var groupDevices = new ArrayList<Device>();
            for (var device : devices) {
                if (favoritesOnly && !favorite(device.key())) continue;
                if ((device.known() ? device.online() ? 0 : 2 : 1) == group) groupDevices.add(device);
            }
            if (groupDevices.isEmpty()) continue;
            var title = ui.label((group == 0 ? "在线设备" : group == 1 ? "最近连接" : "离线设备") + "  " + groupDevices.size(), 14, MUTED, false);
            rows.addView(title, space(15));
            for (var device : groupDevices) rows.addView(tile(device), space(10));
        }
        if (rows.getChildCount() == 0) {
            var empty = column();
            empty.setGravity(Gravity.CENTER);
            empty.setBackground(ui.shape(SURFACE, 0, 10));
            empty.setPadding(dp(14), dp(30), dp(14), dp(22));
            var graphic = new android.widget.ImageView(context);
            graphic.setImageDrawable(new RemoteArt(RemoteArt.Icon.DEVICES, ACCENT, dp(46)));
            empty.addView(graphic);
            var note = ui.label(favoritesOnly ? "暂无收藏设备" : "暂无设备", 17, INK, true);
            note.setGravity(Gravity.CENTER);
            empty.addView(note, space(11));
            var desc = ui.label(favoritesOnly ? "点设备旁的更多按钮，选择收藏设备。" : "输入电脑的设备 ID，连接后可在这里再次访问。", 14, MUTED, false);
            desc.setGravity(Gravity.CENTER);
            empty.addView(desc, space(7));
            var assist = plain("远程协助", 14, () -> select(true));
            assist.setTextColor(ACCENT);
            empty.addView(assist, space(8));
            rows.addView(empty, space(14));
        }
    }

    private String status(Device device) {
        return device.known() ? device.online() ? "在线" : "离线" : "已保存";
    }

    private View tile(Device device) {
        var row = new LinearLayout(context);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setBackground(ui.shape(SURFACE, 0, 10));
        var cover = new FrameLayout(context);
        cover.setBackground(new RemoteArt.Wallpaper(dp(9)));
        cover.setContentDescription(device.name() + " · 设备详情");
        cover.setOnClickListener(v -> detail(device));
        var badge = ui.label(status(device), 11, SURFACE, true);
        badge.setBackground(ui.shape(0xd4131b32, 0, 12));
        badge.setPadding(dp(7), dp(2), dp(7), dp(2));
        var badgeSpace = new FrameLayout.LayoutParams(-2, -2, Gravity.START | Gravity.TOP);
        badgeSpace.setMargins(dp(5), dp(5), 0, 0);
        cover.addView(badge, badgeSpace);
        row.addView(cover, new LinearLayout.LayoutParams(dp(88), -1));
        var label = column();
        label.setGravity(Gravity.CENTER_VERTICAL);
        label.setPadding(dp(12), dp(6), 0, dp(6));
        label.setBackgroundResource(android.R.drawable.list_selector_background);
        var name = ui.label(device.name(), 15, INK, true);
        if (device.known()) name.setContentDescription(device.name() + " · " + status(device));
        name.setSingleLine();
        name.setEllipsize(TextUtils.TruncateAt.END);
        if (favorite(device.key())) name.setTextColor(ACCENT);
        label.addView(name);
        var number = ui.label(device.code(), 13, MUTED, false);
        label.addView(number, space(3));
        label.setOnClickListener(v -> actions.open(device));
        label.setOnLongClickListener(v -> { actions.more(v, device); return true; });
        label.setMinimumHeight(dp(76));
        row.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
        var more = plain("⋯", 20, () -> {});
        more.setContentDescription("设备操作 · " + device.name());
        more.setOnClickListener(v -> actions.more(v, device));
        more.setPadding(0, 0, 0, 0);
        row.addView(more, new LinearLayout.LayoutParams(dp(48), -1));
        return row;
    }

    void detail(Device device) {
        opened = device.key();
        heading.setText(device.name());
        filter.setVisibility(View.GONE);
        devicePage.setVisibility(View.GONE);
        detailPage.setVisibility(View.VISIBLE);
        detailPage.removeAllViews();
        var top = plain("‹   我的设备", 14, () -> select(false));
        top.setGravity(Gravity.START | Gravity.CENTER_VERTICAL);
        top.setTextColor(ACCENT);
        top.setPadding(0, 0, 0, 0);
        detailPage.addView(top, new LinearLayout.LayoutParams(-1, dp(44)));
        var hero = plain("进入桌面   →", 18, () -> actions.open(device));
        hero.setTextColor(SURFACE);
        hero.setShadowLayer(6, 0, 1, 0xff132f70);
        hero.setGravity(Gravity.CENTER_HORIZONTAL | Gravity.BOTTOM);
        hero.setPadding(0, 0, 0, dp(20));
        hero.setBackground(new RemoteArt.Wallpaper(dp(10)));
        detailPage.addView(hero, new LinearLayout.LayoutParams(-1, dp(185)));
        var tools = new LinearLayout(context);
        tools.setBackground(ui.shape(SURFACE, 0, 10));
        var star = plain(favorite(device.key()) ? "取消收藏" : "收藏设备", 14, () -> toggleFavorite(device.key()));
        tools.addView(star, new LinearLayout.LayoutParams(0, dp(54), 1));
        if (device.code().matches("[1-9][0-9]{8}")) {
            var wake = plain("远程开机", 14, () -> actions.wake(device));
            tools.addView(wake, new LinearLayout.LayoutParams(0, dp(54), 1));
        }
        var more = plain("更多", 14, () -> {});
        more.setOnClickListener(v -> actions.more(v, device));
        tools.addView(more, new LinearLayout.LayoutParams(0, dp(54), 1));
        detailPage.addView(tools, space(5));
        detailPage.addView(ui.label(status(device) + "    ·    设备 ID    " + device.code(), 14, MUTED, false), space(18));
        scroll.scrollTo(0, 0);
    }
}
