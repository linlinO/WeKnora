package sshguard

import (
	"strings"
	"testing"
)

func TestReadOnlyCommandGuard(t *testing.T) {
	allowed := []string{
		"ls -la /opt/log/",
		"tail -n 200 /opt/log/xanole.log | grep -i alarm | head -n 50",
		"ps -ef | grep xanole | grep -v grep",
		"systemctl status xanole",
		"docker ps",
		"docker logs --tail 100 xanole",
		"kubectl get pods -A",
		"grep 'a>b' /opt/log/xanole.log",
		"docker ps 2>/dev/null | head -n 20",
		"mysql -uroot -e 'SELECT id, status FROM alarm LIMIT 10'",
		"redis-cli -p 6379 GET point:0_4171_1_1_0",
		"curl -s http://127.0.0.1:16880/debug/event_rules",
	}
	for _, cmd := range allowed {
		if _, err := ValidateReadOnlyCommand(cmd); err != nil {
			t.Errorf("expected allowed command %q, got error: %v", cmd, err)
		}
	}

	blocked := []string{
		"rm -rf /opt/log/test.log",
		"echo test > /tmp/a.txt",
		"cat /opt/log/a.log >> /tmp/b.log",
		"sed -i 's/foo/bar/g' /opt/conf/app.conf",
		"systemctl restart xanole",
		"docker rm -f xanole",
		"kubectl delete pod xanole-0",
		"find /opt/log -name '*.tmp' -delete",
		"awk '{system(\"rm -rf /tmp/x\")}' /opt/log/a.log",
		"cat /opt/log/a.log; rm /tmp/x",
		"cat /opt/log/a.log && touch /tmp/x",
		"cat $(whoami)",
		"cat `id`",
		"mysql -uroot -e 'DELETE FROM alarm WHERE id=1'",
		"redis-cli FLUSHALL",
		"curl -X POST http://127.0.0.1:8080/restart",
		"curl http://127.0.0.1/a -o /tmp/a",
	}
	for _, cmd := range blocked {
		if _, err := ValidateReadOnlyCommand(cmd); err == nil {
			t.Errorf("expected blocked command %q, but it was allowed", cmd)
		}
	}
}

func TestValidateAllowedTarget(t *testing.T) {
	// Default (empty allowlist): blocks loopback/localhost/link-local, allows private/public IPs
	if err := ValidateAllowedTarget("127.0.0.1", ""); err == nil {
		t.Fatal("expected loopback to be blocked by default")
	}
	if err := ValidateAllowedTarget("localhost", ""); err == nil {
		t.Fatal("expected localhost to be blocked by default")
	}
	if err := ValidateAllowedTarget("169.254.169.254", ""); err == nil {
		t.Fatal("expected link-local metadata IP to be blocked by default")
	}
	if err := ValidateAllowedTarget("192.168.20.157", ""); err != nil {
		t.Fatalf("expected private IP to be allowed when allowlist empty, got %v", err)
	}

	// Explicit allowlist (CIDR + exact IP + wildcard domain)
	rules := "192.168.20.0/24, 10.0.1.5, *.npc.example.com"
	if err := ValidateAllowedTarget("192.168.20.157", rules); err != nil {
		t.Fatalf("expected CIDR match, got %v", err)
	}
	if err := ValidateAllowedTarget("10.0.1.5", rules); err != nil {
		t.Fatalf("expected exact IP match, got %v", err)
	}
	if err := ValidateAllowedTarget("bj01.npc.example.com", rules); err != nil {
		t.Fatalf("expected wildcard domain match, got %v", err)
	}
	if err := ValidateAllowedTarget("10.0.2.5", rules); err == nil {
		t.Fatal("expected non-matching IP to be rejected")
	}
	if err := ValidateAllowedTarget("evil.com", rules); err == nil {
		t.Fatal("expected non-matching domain to be rejected")
	}
}

func TestMultiHopAndCompressor(t *testing.T) {
	if _, _, err := BuildMultiHopRemoteCommand("ps -ef", []string{"master"}, "single"); err == nil {
		t.Fatal("single mode must block multi-hop")
	}
	cmd, route, err := BuildMultiHopRemoteCommand("tail -n 20 /opt/log/a.log", []string{"master", "docker:xanole"}, "cluster")
	if err != nil || route != "master -> docker:xanole" || !strings.Contains(cmd, "docker exec -i xanole sh -c") {
		t.Fatalf("unexpected multihop command: route=%q cmd=%q err=%v", route, cmd, err)
	}
	if _, _, err := BuildMultiHopRemoteCommand("ps", []string{"n1", "n2", "n3", "n4"}, "multi"); err == nil {
		t.Fatal("expected >3 hops to be rejected")
	}

	raw := strings.Join([]string{
		"2026-12-15 10:00:01 INFO heartbeat ok",
		"2026-12-15 10:00:02 ERROR connect refused 0x10a",
		"2026-12-15 10:00:03 ERROR connect refused 0x20b",
		"2026-12-15 10:00:04 ERROR connect refused 0x30c",
		"",
	}, "\n")
	out, stats := CompressLogOutput(raw)
	if stats.DroppedHeartbeat != 1 || stats.MergedDuplicates != 2 || !strings.Contains(out, "×3") {
		t.Fatalf("unexpected compression stats=%+v out=%q", stats, out)
	}
}

func TestFormatAuthHint(t *testing.T) {
	ctxHint := formatAuthHint("root", "context")
	if !strings.Contains(ctxHint, "账号=root") || !strings.Contains(ctxHint, "上下文自定义凭据") {
		t.Fatalf("unexpected context auth hint: %q", ctxHint)
	}
	defHint := formatAuthHint("ops", "default")
	if !strings.Contains(defHint, "账号=ops") || !strings.Contains(defHint, "系统默认凭据") {
		t.Fatalf("unexpected default auth hint: %q", defHint)
	}
}

func TestDynamicCommandPolicyAndHardDenylist(t *testing.T) {
	policy := CommandPolicy{
		ExtraRules: strings.Join([]string{
			"# 现场常用只读工具",
			"monit:summary,status,procmatch",
			"gs_om:status",
			"nginx:-t,-T,-v,-V",
			"ethtool",
		}, "\n"),
		DisabledCommands: "curl, mysql",
	}

	// 1. Allowed via dynamic policy
	allowed := []string{
		"monit summary",
		"monit status | head -n 30",
		"gs_om -t status",
		"nginx -t",
		"ethtool eth0",
		"ps -ef | grep monit",
	}
	for _, cmd := range allowed {
		if _, err := ValidateReadOnlyCommandWithPolicy(cmd, policy); err != nil {
			t.Errorf("expected allowed under dynamic policy: %q, got err: %v", cmd, err)
		}
	}

	// 2. Blocked under dynamic policy (wrong subcommand, disabled builtin, shell chaining)
	blocked := []string{
		"monit restart all",
		"monit",
		"gs_om -t stop",
		"nginx -s reload",
		"curl -s http://127.0.0.1:8080/health",
		"mysql -uroot -e 'SELECT 1'",
		"monit summary && rm -rf /tmp/x",
	}
	for _, cmd := range blocked {
		if _, err := ValidateReadOnlyCommandWithPolicy(cmd, policy); err == nil {
			t.Errorf("expected blocked under dynamic policy: %q", cmd)
		}
	}

	// 3. ParseCommandPolicy rejects hard-forbidden binaries, mutating subcommands, and overriding guarded builtins
	badPolicies := []CommandPolicy{
		{ExtraRules: "rm"},
		{ExtraRules: "bash"},
		{ExtraRules: "python3"},
		{ExtraRules: "sudo"},
		{ExtraRules: "monit:summary,restart"},
		{ExtraRules: "docker"},
		{ExtraRules: "sed"},
		{ExtraRules: "tar"},
		{ExtraRules: "ping"},
		{ExtraRules: "timeout"},
		{ExtraRules: "monit:"},
	}
	for _, bp := range badPolicies {
		if _, err := ParseCommandPolicy(bp); err == nil {
			t.Errorf("expected ParseCommandPolicy to reject %+v", bp)
		}
	}

	// 4. Builtin metadata populated for Settings UI
	meta := BuiltinWhitelistMetadata()
	if len(meta.Categories) < 4 || len(meta.Presets) == 0 || len(meta.ForbiddenCommands) == 0 {
		t.Fatalf("unexpected BuiltinWhitelistMetadata: %+v", meta)
	}
}

func TestExtendedReadOnlyArchiveAndDiagGuards(t *testing.T) {
	allowed := []string{
		"tar -ztvf /opt/backup/logs.tar.gz",
		"tar ztvf /opt/backup/logs.tar.gz",
		"tar -xOf /opt/backup/logs.tar.gz app.log | tail -n 50",
		"tar --extract --to-stdout -f /opt/backup/logs.tar.gz app.log",
		"unzip -l /opt/backup/logs.zip",
		"unzip -p /opt/backup/logs.zip error.log | grep FATAL",
		"gzip -l /opt/log/app.log.gz",
		"gzip -t /opt/log/app.log.gz",
		"gzip -dc /opt/log/app.log.gz | tail -n 20",
		"xzcat /opt/log/app.log.xz | head -n 20",
		"bzcat /opt/log/app.log.bz2 | head -n 20",
		"jq '.error' /opt/log/events.json",
		"diff -u /opt/conf/a.conf /opt/conf/b.conf",
		"ping -c 4 192.168.20.1",
		"ping -c2 192.168.20.1",
		"timeout 10 ping -c 2 192.168.20.1",
		"timeout 30s zgrep FATAL /opt/log/xanole-*.log.gz",
	}
	for _, cmd := range allowed {
		if _, err := ValidateReadOnlyCommand(cmd); err != nil {
			t.Errorf("expected allowed %q, got error: %v", cmd, err)
		}
	}

	blocked := []string{
		"tar -czf /tmp/out.tar.gz /opt/log",
		"tar czf /tmp/out.tar.gz /opt/log",
		"tar -xf /opt/backup/logs.tar.gz",
		"tar -xOf /opt/backup/logs.tar.gz --to-command=sh",
		"tar -tf /opt/backup/logs.tar.gz --remove-files",
		"tar -tf /opt/backup/logs.tar.gz --checkpoint-action=exec=id",
		"tar",
		"unzip /opt/backup/logs.zip",
		"unzip -l /opt/backup/logs.zip -d /tmp/out",
		"unzip",
		"gzip /opt/log/app.log",
		"gzip -d /opt/log/app.log.gz",
		"ping 192.168.20.1",
		"ping -c 21 192.168.20.1",
		"ping -c 0 192.168.20.1",
		"ping -f -c 2 192.168.20.1",
		"timeout 10 timeout 5 ps -ef",
		"timeout 301 ps -ef",
		"timeout 0 ps -ef",
		"timeout 10 rm -rf /tmp/x",
		"timeout 10 tar -xf /opt/backup/logs.tar.gz",
		"timeout 10",
	}
	for _, cmd := range blocked {
		if _, err := ValidateReadOnlyCommand(cmd); err == nil {
			t.Errorf("expected blocked %q, but it was allowed", cmd)
		}
	}
}
