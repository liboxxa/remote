// Local, visible visual target. Never reads input outside this form.
using System;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Windows.Forms;

internal sealed class InteractionProbe : Form
{
    readonly Stopwatch clock = Stopwatch.StartNew();
    readonly Timer timer = new Timer { Interval = 33 };
    readonly StreamWriter results;
    readonly Button test = new Button(), motion = new Button();
    int presses, releases, generation;
    bool moving;
    long phase;

    [STAThread]
    static void Main(string[] args)
    {
        if (args.Length != 1) return;
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        using (var window = new InteractionProbe(args[0])) Application.Run(window);
    }

    InteractionProbe(string output)
    {
        results = new StreamWriter(File.Open(output, FileMode.CreateNew, FileAccess.Write, FileShare.ReadWrite)) { AutoFlush = true };
        results.WriteLine("unix_ms,elapsed_ms,event,count");
        Text = "远程画面与点击测试  ·  关闭本窗口即结束记录";
        StartPosition = FormStartPosition.CenterScreen;
        DoubleBuffered = true;
        BackColor = Color.FromArgb(241,245,251);
        Font = new Font("Microsoft YaHei UI", 11);
        ClientSize = new Size(750, 426);
        MinimumSize = new Size(450, 350);
        FormBorderStyle = FormBorderStyle.Sizable;
        Controls.Add(test);
        Controls.Add(motion);
        test.Text = "点这里   0";
        test.FlatStyle = motion.FlatStyle = FlatStyle.Flat;
        test.FlatAppearance.BorderSize = motion.FlatAppearance.BorderSize = 0;
        test.BackColor = Color.RoyalBlue;
        test.ForeColor = Color.White;
        test.Font = new Font(Font.FontFamily, 19, FontStyle.Bold);
        motion.Text = "开始滚动 30 秒";
        motion.BackColor = Color.White;
        test.MouseDown += delegate(object sender, MouseEventArgs e) {
            if (e.Button != MouseButtons.Left) return;
            generation++;
            Mark("down", ++presses);
            test.BackColor = (presses & 1) == 1 ? Color.SeaGreen : Color.RoyalBlue;
            test.Text = "点这里   " + presses;
            test.Update();
            Mark("paint", presses);
        };
        test.MouseUp += delegate(object sender, MouseEventArgs e) {
            if (e.Button == MouseButtons.Left) Mark("up", ++releases);
        };
        motion.Click += delegate { Animate(!moving); };
        timer.Tick += delegate {
            if (clock.ElapsedMilliseconds - phase >= 30000) Animate(false);
            Invalidate();
        };
        Resize += delegate { AlignButtons(); };
        AlignButtons();
        Mark("open", 0);
        FormClosed += delegate { timer.Dispose(); Mark("close", generation); results.Dispose(); };
    }

    void Mark(string name, int n)
    {
        results.WriteLine("{0},{1},{2},{3}", DateTimeOffset.UtcNow.ToUnixTimeMilliseconds(), clock.ElapsedMilliseconds, name, n);
    }

    void AlignButtons()
    {
        int bottom = ClientSize.Height - 105;
        test.SetBounds(24, bottom, ClientSize.Width - 247, 80);
        motion.SetBounds(ClientSize.Width - 208, bottom, 184, 80);
        Invalidate();
    }

    void Animate(bool enabled)
    {
        moving = enabled;
        phase = clock.ElapsedMilliseconds;
        timer.Enabled = moving;
        motion.Text = moving ? "停止滚动" : "开始滚动 30 秒";
        Mark(moving ? "motion" : "static", presses);
        Invalidate();
    }

    protected override void OnPaint(PaintEventArgs e)
    {
        base.OnPaint(e);
        int w = ClientSize.Width, h = ClientSize.Height - 130;
        var g = e.Graphics;
        g.DrawString("画面测试    先点蓝色按钮，再试滚动画面。", Font, Brushes.MidnightBlue, 24, 16);
        g.DrawString("仅统计本窗口按钮的次数与时间，不记录键盘或桌面内容。", Font, Brushes.SlateGray, 24, 46);
        g.SetClip(new Rectangle(24, 84, w - 48, Math.Max(1, h - 84)));
        int shift = moving ? (int)((clock.ElapsedMilliseconds - phase) / 4 % 384) : 0;
        for (int i = -1; i <= (h-84)/32+1; i++) {
            int y = 84 + i * 32 - shift % 32;
            int n = (i + 1 + shift / 32) % 12;
            g.FillRectangle(n % 2 == 0 ? Brushes.White : Brushes.AliceBlue, 24, y, w-48, 32);
            g.DrawString("  " + (n+1).ToString("00") + "     远程控制   细小文字   ABCDEFG   0123456789   画面清晰度", Font,
                n % 3 == 0 ? Brushes.RoyalBlue : Brushes.DarkSlateGray, 30, y+4);
            g.FillRectangle(Brushes.Coral, w-88, y+3, 32, 24);
            g.FillRectangle(Brushes.DodgerBlue, w-52, y+3, 19, 24);
        }
    }
}
