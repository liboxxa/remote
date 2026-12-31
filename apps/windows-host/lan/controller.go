package main

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"remote/internal/rendezvous"
)

var controllerCode = regexp.MustCompile(`^[1-9][0-9]{8}$`)
var controllerGrant = regexp.MustCompile(`(?m)^a=x-romate-saved-access:(rg1-[A-Za-z0-9_-]{43})\r?\n`)

type controllerOptions struct {
	Proxy                                        string
	Signal, Certificate, Profile, Code, Password string
	PhoneInvitation                              string
	Automatic                                    bool
}

type controllerCommand struct {
	Type, Value string
	Round       uint32
}

type controllerRecord struct{ Host, Grant string }

type windowsController struct {
	client                        rendezvous.Client
	identity                      *hostDevice
	invite                        rendezvous.Invitation
	restart                       *rendezvous.Invitation
	host, mode, token, recordPath string
	nextRound                     uint32
	phone                         bool
}

func runController(input io.Reader, output io.Writer) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	write := json.NewEncoder(output)
	send := func(kind string, value any) bool {
		return write.Encode(map[string]any{"type": kind, "data": value}) == nil
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 128*1024)
	var options controllerOptions
	if !scanner.Scan() || json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "\ufeff")), &options) != nil {
		send("error", "连接设置无效。")
		return
	}
	commands := make(chan controllerCommand, 4)
	go func() {
		defer cancel()
		for scanner.Scan() {
			var command controllerCommand
			if json.Unmarshal(scanner.Bytes(), &command) != nil || command.Type == "stop" {
				return
			}
			select {
			case commands <- command:
			case <-ctx.Done():
				return
			}
		}
	}()
	controller, err := prepareWindowsController(ctx, options)
	options.Password = ""
	options.PhoneInvitation = ""
	if err != nil {
		if ctx.Err() == nil {
			send("error", err.Error())
		}
		return
	}
	defer controller.client.HTTP.CloseIdleConnections()
	defer clear(controller.invite.Seed[:])
	config, err := controller.candidates(ctx)
	if err != nil || !send("candidates", config.Servers) {
		if err != nil {
			send("error", "无法获取连接路径，请重试。")
		}
		return
	}
	negotiated := false
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case command := <-commands:
			if controller.phone && command.Type != "offer" {
				continue
			}
			switch command.Type {
			case "offer":
				if negotiated {
					continue
				}
				if controller.phone {
					send("status", "等待手机确认 · 仅观看 · 核对码 "+rendezvous.SHA256Hex([]byte(command.Value))[:8])
				} else {
					send("status", "正在等待 Windows 确认连接…")
				}
				answer, err := controller.answer(ctx, command.Value, 0)
				if err != nil {
					if ctx.Err() == nil {
						send("error", err.Error())
					}
					return
				}
				negotiated = true
				if !send("answer", answer) {
					return
				}
			case "restart-key":
				if !negotiated || controller.restart != nil || !rendezvous.ValidToken(command.Value, 32) {
					continue
				}
				secret, _ := base64.RawURLEncoding.DecodeString(command.Value)
				controller.restart = &rendezvous.Invitation{ID: controller.invite.ID}
				copy(controller.restart.Seed[:], secret)
				clear(secret)
				defer clear(controller.restart.Seed[:])
				if !send("restart-ready", nil) {
					return
				}
			case "restart-candidates":
				if controller.restart == nil || command.Round == 0 || command.Round != controller.nextRound {
					continue
				}
				candidateCtx, stop := context.WithTimeout(ctx, 4*time.Second)
				config, err := controller.candidates(candidateCtx)
				stop()
				if err != nil {
					if rendezvous.TemporaryExchangeError(err) {
						send("restart-defer", command.Round)
					} else {
						send("restart-disabled", command.Round)
					}
					continue
				}
				if !send("restart-candidates", map[string]any{"round": command.Round, "iceServers": config.Servers}) {
					return
				}
			case "restart":
				if controller.restart == nil || command.Round == 0 || command.Round != controller.nextRound {
					continue
				}
				answer, err := controller.answer(ctx, command.Value, command.Round)
				if err != nil {
					if handoffAttribute(command.Value, "standby") != "" && ctx.Err() == nil {
						// This round may already have been consumed. Do not
						// reuse it or tear down the working authenticated path.
						controller.nextRound = 0
						if !send("restart-disabled", command.Round) {
							return
						}
						continue
					}
					// The same round can never be replaced by a new encrypted
					// offer. Publish/Await have retried within the original deadline.
					if ctx.Err() == nil {
						send("error", err.Error())
					}
					return
				}
				controller.nextRound++
				if !send("restart-answer", map[string]any{"round": command.Round, "sdp": answer}) {
					return
				}
			}
		}
	}
}

func prepareWindowsController(ctx context.Context, options controllerOptions) (*windowsController, error) {
	if options.PhoneInvitation != "" {
		return preparePhoneViewer(options)
	}
	if !controllerCode.MatchString(options.Code) || !filepath.IsAbs(options.Profile) {
		return nil, errors.New("请输入九位设备 ID。")
	}
	identity, err := loadHostDevice(filepath.Join(options.Profile, "controller-identity"), false)
	if err != nil {
		return nil, errors.New("无法读取本机控制身份。")
	}
	origin, err := rendezvous.Origin(options.Signal)
	if err != nil {
		return nil, errors.New("信令地址无效。")
	}
	httpClient, _, err := signalingClient(options.Certificate, options.Proxy)
	if err != nil {
		return nil, errors.New("无法读取信令证书。")
	}
	client := rendezvous.Client{Origin: origin, HTTP: httpClient}
	lookup, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	link, err := client.LookupDevice(lookup, options.Code)
	if err != nil {
		httpClient.CloseIdleConnections()
		return nil, errors.New("找不到在线设备，或该设备正在处理连接。")
	}
	host, public, err := rendezvous.VerifyDevice(link.Proof, rendezvous.DirectoryKeyKind, rendezvous.DirectoryMode,
		link.Lease, link.ID)
	if err != nil {
		return nil, errors.New("无法验证被控设备身份。")
	}
	path := filepath.Join(options.Profile, "controller-access-"+rendezvous.SHA256Hex([]byte(origin+"\n"+options.Code))+".dpapi")
	saved := readControllerRecord(path)
	if saved.Host != "" && saved.Host != host {
		return nil, errors.New("设备身份已变化，请核对被控设备。")
	}
	password := []byte(options.Password)
	if options.Automatic {
		if saved.Grant == "" {
			return nil, errors.New("password-required")
		}
		password = []byte(saved.Grant)
	}
	defer clear(password)
	public, supportsPassword := strings.CutSuffix(public, "\n"+rendezvous.DirectoryPasswordMode)
	if len(password) != 0 && (!supportsPassword || !rendezvous.ValidDirectoryPassword(password)) {
		return nil, errors.New("被控设备未开启密码连接，或设备密码格式无效。")
	}
	invite, err := rendezvous.NewInvitation()
	if err != nil {
		return nil, err
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	digest := rendezvous.DirectorySeedContext(link.Lease, invite.ID, host, identity.id)
	envelope, err := rendezvous.SealDirectoryEnvelope(ephemeral, public, digest, invite.Seed, password)
	if err != nil {
		return nil, errors.New("无法验证被控设备临时密钥。")
	}
	kind, mode := rendezvous.DirectoryRequestKind, rendezvous.DirectoryMode
	if saved.Host == "" {
		kind, mode = rendezvous.DirectoryPairKind, "pair"
	}
	proof, err := rendezvous.SignDevice(identity.key, kind, rendezvous.DirectoryMode, invite.ID, host, envelope)
	if err != nil {
		return nil, err
	}
	ready, err := client.RequestDeviceLink(lookup, link, invite.ID, proof)
	if err != nil {
		return nil, errors.New("等待被控设备响应超时，请重试。")
	}
	if !ready {
		if options.Automatic {
			_ = writeControllerRecord(path, controllerRecord{Host: host})
			return nil, errors.New("password-required")
		}
		return nil, errors.New("被控设备拒绝连接。请核对密码或等待本机批准。")
	}
	token, err := invite.GuestToken()
	if err != nil {
		return nil, err
	}
	return &windowsController{client: client, identity: identity, invite: invite, host: host, mode: mode,
		token: token, recordPath: path, nextRound: 1}, nil
}

// A phone invite is never a saved desktop identity. It may only target
// the already configured HTTPS origin and certificate. Neither the room
// seed nor a remembered desktop grant is exposed to the embedded page.
func preparePhoneViewer(options controllerOptions) (*windowsController, error) {
	invalid := errors.New("请粘贴完整的手机观看邀请，并确认两端使用同一信令服务。")
	if options.Code != "" || options.Password != "" || options.Automatic || len(options.PhoneInvitation) > 512 {
		return nil, invalid
	}
	fields := strings.Fields(options.PhoneInvitation)
	origin, err := rendezvous.Origin(options.Signal)
	if err != nil || len(fields) != 5 || (fields[0] != "remote-view" && fields[0] != "romate-view") || fields[1] != origin ||
		!rendezvous.ValidToken(fields[2], 16) || !rendezvous.ValidToken(fields[3], 32) {
		return nil, invalid
	}
	client, pin, err := signalingClient(options.Certificate, options.Proxy)
	if err != nil || pin == "-" || fields[4] != pin {
		return nil, invalid
	}
	viewer := &windowsController{
		client: rendezvous.Client{Origin: origin, HTTP: client}, phone: true,
		invite: rendezvous.Invitation{ID: fields[2]},
	}
	seed, err := base64.RawURLEncoding.Strict().DecodeString(fields[3])
	if err != nil {
		return nil, invalid
	}
	copy(viewer.invite.Seed[:], seed)
	clear(seed)
	viewer.token, err = viewer.invite.GuestToken()
	if err != nil {
		return nil, invalid
	}
	return viewer, nil
}

func (c *windowsController) candidates(ctx context.Context) (rendezvous.Configuration, error) {
	return c.client.Candidates(ctx, c.invite.ID, c.token)
}

func (c *windowsController) answer(ctx context.Context, sdp string, round uint32) (string, error) {
	if len(sdp) == 0 || len(sdp) > rendezvous.MaxSDP {
		return "", errors.New("连接描述无效。")
	}
	invitation, offer, answer := &c.invite, rendezvous.Offer, rendezvous.Answer
	limit := rendezvous.TTL
	description := sdp
	if c.phone {
		if round != 0 {
			return "", errors.New("手机观看需要新邀请。")
		}
	} else if round == 0 {
		var err error
		description, err = rendezvous.SignDevice(c.identity.key, offer, c.mode, invitation.ID, c.host, sdp)
		if err != nil {
			return "", err
		}
	} else {
		invitation, offer, answer = c.restart, rendezvous.RestartDirection(round, offer), rendezvous.RestartDirection(round, answer)
		limit = 12 * time.Second
	}
	exchange, stop := context.WithTimeout(ctx, limit)
	defer stop()
	packet, err := invitation.Seal(offer, description)
	if err != nil {
		return "", err
	}
	if err := c.client.Publish(exchange, invitation.ID, offer, c.token, packet); err != nil {
		return "", errors.New("发送连接请求失败。")
	}
	packet, err = c.client.Await(exchange, invitation.ID, answer, c.token)
	if err != nil {
		return "", errors.New("等待被控设备确认超时。")
	}
	response, err := invitation.Open(answer, packet)
	if err != nil || response == declinedAnswer {
		return "", errors.New("被控设备拒绝或结束了本次连接。")
	}
	if round != 0 || c.phone {
		return response, nil
	}
	host, response, err := rendezvous.VerifyDevice(response, "answer/"+rendezvous.SHA256Hex([]byte(sdp)), c.mode, invitation.ID, c.identity.id)
	if err != nil || host != c.host {
		return "", errors.New("无法验证被控设备应答。")
	}
	saved := readControllerRecord(c.recordPath)
	saved.Host = c.host
	if match := controllerGrant.FindStringSubmatch(response); match != nil {
		saved.Grant = match[1]
		response = controllerGrant.ReplaceAllString(response, "")
	}
	if err := writeControllerRecord(c.recordPath, saved); err != nil {
		return "", errors.New("无法保存此设备的身份。")
	}
	return response, nil
}

func readControllerRecord(path string) controllerRecord {
	var record controllerRecord
	f, err := os.Open(path)
	if err != nil {
		return record
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 2049))
	if err != nil || len(data) > 2048 {
		return record
	}
	raw, err := protectDeviceKey(data, true)
	if err != nil {
		return record
	}
	defer clear(raw)
	if json.Unmarshal(raw, &record) != nil || !rendezvous.ValidDeviceID(record.Host) {
		return controllerRecord{}
	}
	if !strings.HasPrefix(record.Grant, "rg1-") || !rendezvous.ValidToken(strings.TrimPrefix(record.Grant, "rg1-"), 32) {
		record.Grant = ""
	}
	return record
}

func writeControllerRecord(path string, record controllerRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	defer clear(raw)
	data, err := protectDeviceKey(raw, false)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "access-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
