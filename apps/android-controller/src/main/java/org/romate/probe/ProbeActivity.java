package org.romate.probe;

import android.app.Activity;
import android.content.Intent;
import android.net.Uri;
import android.os.Bundle;
import android.view.SurfaceHolder;
import android.view.SurfaceView;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;

public final class ProbeActivity extends Activity implements SurfaceHolder.Callback {
    private static final int SELECT_CLIP = 1;
    private TextView status;
    private SurfaceHolder surface;
    private Uri clip;
    private CheckBox softwareFallback;
    private final ExecutorService decoder = Executors.newSingleThreadExecutor();
    private Future<?> playback;
    private boolean resumed;
    private boolean pending;
    private int generation;

    @Override
    public void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        var layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setOnApplyWindowInsetsListener((view, insets) -> {
            var bars = insets.getInsets(android.view.WindowInsets.Type.systemBars());
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            return insets;
        });
        var choose = new Button(this);
        choose.setText("选择 H.264 验证文件");
        choose.setOnClickListener(view -> {
            var picker = new Intent(Intent.ACTION_OPEN_DOCUMENT);
            picker.addCategory(Intent.CATEGORY_OPENABLE);
            picker.setType("video/mp4");
            startActivityForResult(picker, SELECT_CLIP);
        });
        var replay = new Button(this);
        replay.setText("重新验证");
        replay.setOnClickListener(view -> {
            stopPlayback();
            pending = clip != null;
            startPlayback();
        });
        softwareFallback = new CheckBox(this);
        softwareFallback.setText("可回退软件解码");
        status = new TextView(this);
        status.setText("选择 Windows 验证程序生成的 MP4。");
        var screen = new SurfaceView(this);
        screen.getHolder().addCallback(this);
        layout.addView(choose);
        layout.addView(replay);
        layout.addView(softwareFallback);
        layout.addView(status);
        layout.addView(screen, new LinearLayout.LayoutParams(-1, 0, 1));
        setContentView(layout);
    }

    @Override
    protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        if (request == SELECT_CLIP && result == RESULT_OK && data != null && data.getData() != null) {
            stopPlayback();
            clip = data.getData();
            pending = true;
            startPlayback();
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        resumed = true;
        startPlayback();
    }

    @Override
    protected void onPause() {
        resumed = false;
        stopPlayback();
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        stopPlayback();
        decoder.shutdownNow();
        super.onDestroy();
    }

    @Override
    public void surfaceCreated(SurfaceHolder holder) {
        surface = holder;
        startPlayback();
    }

    @Override
    public void surfaceChanged(SurfaceHolder holder, int format, int width, int height) {}

    @Override
    public void surfaceDestroyed(SurfaceHolder holder) {
        surface = null;
        stopPlayback();
    }

    private void startPlayback() {
        if (!pending || !resumed || surface == null) {
            return;
        }
        pending = false;
        int run = ++generation;
        var uri = clip;
        var output = surface.getSurface();
        boolean allowSoftware = softwareFallback.isChecked();
        status.setText("正在验证 H.264 解码…");
        playback = decoder.submit(() -> {
            try {
                var result = HardwareDecoder.play(this, uri, output, allowSoftware);
                showResult(run, result);
            } catch (InterruptedException stopped) {
                Thread.currentThread().interrupt();
            } catch (Exception failure) {
                showResult(run, "验证失败 · " + failure.getMessage());
            }
        });
    }

    private void stopPlayback() {
        generation++;
        if (playback != null) {
            playback.cancel(true);
            playback = null;
            status.setText("可重新运行 H.264 解码验证。");
        }
    }

    private void showResult(int run, String result) {
        runOnUiThread(() -> {
            if (run == generation) {
                playback = null;
                status.setText(result);
            }
        });
    }
}
