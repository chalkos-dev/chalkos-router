# The VM check dataplane: the router's forwarding plane on one VM, with network namespaces as its
# clients and server. The router image's own renderers render config.yaml, as the image's tests
# render an example, and the VM runs what they rendered: networkd's units, with a VRF of its own,
# the kernel settings, the firewall's ruleset, which chalkos-router firewall load loads, and Jool's NAT64 instance, which
# chalkos-router nat64 apply brings up with Jool's kernel module. The check shows:
#   - forwarding through the zone firewall: the LAN reaches the WAN, the WAN not the LAN;
#   - VRF separation: the tenant's client reaches the WAN only once routes leak between the VRF's
#     table and the main one;
#   - NAT64: an IPv6-only client reaches an IPv4 server at 64:ff9b::/96, masqueraded;
#   - VRRP: a virtual router's address as a client's gateway, through the device of its virtual MAC
#     address, in the default VRF and in a VRF, behind the strict reverse-path filter;
#   - conntrackd: the image's conntrackd.service on the rendered config synchronises a forwarded
#     connection with a peer's conntrackd in a namespace, which writes it into the namespace's
#     connection table, and writes the peer's connection into the router's;
#   - WireGuard: networkd creates wg0 with its key from its credential, the firewall accepts the
#     tunnel's port, and a site in a namespace, with a WireGuard link of its own, reaches the WAN
#     through the tunnel;
#   - CAKE: networkd shapes what wan0 sends, and router-shaper redirects what arrives on it to the
#     IFB device ifb-wan, whose CAKE shapes the download, and removes the redirect without a Shaper;
#   - probes: router-probe pings a next hop's probe address through its link and, while it gets no
#     answer, as when the link is down, sends the new connections of its policy to the main table,
#     and those from a VRF's link to the VRF's table, past a later rule that matches any link;
#   - the status hook's NAT64 and LLDP blocks, with chalkos-router-hooks run as chalkd runs a hook:
#     a transient unit with chalkd's properties for hooks and the image's sandbox of the status hook.
{
  pkgs,
  lib,
  nixos,
}:
let
  # The router image with a test of config.yaml, whose outputs the check runs.
  tested = nixos.extendModules {
    modules = [
      {
        chalkos.tests.dataplane = {
          node = "r1";
          config = ./config.yaml;
        };
      }
    ];
  };
  outputs = "${tested.config.system.build.chalkosTestResults}/dataplane/outputs";
  # The image's conntrackd.service, whose config the test copies into the output's directory.
  conntrackd = tested.config.systemd.services.conntrackd;
  conntrackdDir = tested.config.chalkos.outputs.conntrackd.dir;
  # The image's router-shaper.service, whose file the test copies into the output's directory.
  shaper = tested.config.systemd.services.router-shaper;
  shaperDir = tested.config.chalkos.outputs.router-shaper.dir;
  # The image's router-probe.service, whose files the test copies into the output's directory.
  probe = tested.config.systemd.services.router-probe;
  probeDir = tested.config.chalkos.outputs.router-probe.dir;
  # The peer's conntrackd in the namespace peer, the other end of the router's sync0.
  peerConntrackd = pkgs.writeText "peer-conntrackd.conf" ''
    Sync {
      Mode FTFW {
        DisableExternalCache yes
      }
      UDP {
        IPv4_address 100.65.0.2
        IPv4_Destination_Address 100.65.0.1
        Port 3780
        Interface eth0
        Checksum yes
      }
    }
    General {
      Systemd no
      LockFile /run/peer-conntrackd/lock
      UNIX {
        Path /run/peer-conntrackd/ctl
      }
    }
  '';
  chalkos-router = lib.getExe (pkgs.callPackage ../../packages/chalkos-router.nix { });
  status = tested.config.chalkos.hooks.status;
  joolDir = tested.config.chalkos.outputs.jool.dir;
  # A hook unit's properties, as chalkd's hook runner gives them: chalkos's pkg/command.Hardened,
  # then pkg/hook/runner.Floor, then the hook's sandbox.
  hardened = [
    "NoNewPrivileges=yes"
    "ProtectSystem=strict"
    "ProtectHome=yes"
    "ProtectProc=invisible"
    "ProtectKernelTunables=yes"
    "ProtectKernelModules=yes"
    "ProtectKernelLogs=yes"
    "ProtectControlGroups=yes"
    "ProtectClock=yes"
    "ProtectHostname=yes"
    "RestrictRealtime=yes"
    "LockPersonality=yes"
    "MemoryDenyWriteExecute=yes"
    "SystemCallArchitectures=native"
    "SystemCallFilter=@system-service"
    "SystemCallErrorNumber=EPERM"
    "TemporaryFileSystem=/run/chalkos:ro"
    "InaccessiblePaths=-/run/credentials"
    "TasksMax=256"
    "NoExecPaths=/"
    "ExecPaths=/nix/store"
  ];
  floor = [
    "PrivateTmp=yes"
    "CapabilityBoundingSet="
    "AmbientCapabilities="
    "DevicePolicy=closed"
  ];
  value =
    v:
    if lib.isBool v then
      (if v then "yes" else "no")
    else if lib.isList v then
      lib.concatStringsSep " " v
    else
      toString v;
  sandbox = lib.mapAttrsToList (k: v: "${k}=${value v}") status.sandbox;
  properties = lib.concatMapStringsSep " " (p: "--property=${lib.escapeShellArg p}") (
    hardened ++ floor ++ sandbox
  );
  # The hook protocol's call of the status hook, as chalkd sends it on the program's stdin.
  call = pkgs.writeText "status-call.json" (
    builtins.toJSON {
      apiVersion = "hook.chalkos.dev/v1";
      method = "METHOD_RUN";
      callId = "dataplane";
      self = "r1";
      run = {
        hook = "status";
        args = { };
        attempt = 1;
      };
    }
  );
  runHook = pkgs.writeShellScript "run-status-hook" ''
    systemd-run --pipe --wait --quiet --collect ${properties} -- \
      ${lib.escapeShellArgs status.program} <${call}
  '';
in
pkgs.testers.runNixOSTest {
  name = "chalkos-router-dataplane";
  nodes.machine =
    { config, ... }:
    {
      virtualisation.memorySize = 512;
      # The image's unit, with its sandbox and its readiness notification, which the test starts.
      systemd.services.conntrackd = {
        inherit (conntrackd) description unitConfig serviceConfig;
      };
      systemd.services.router-shaper = {
        inherit (shaper) description serviceConfig;
      };
      systemd.services.router-probe = {
        inherit (probe) description path serviceConfig;
      };
      boot.extraModulePackages = [ config.boot.kernelPackages.jool ];
      boot.kernelModules = [
        "jool"
        "vrf"
        "nf_conntrack_netlink"
      ];
      boot.kernel.sysctl = {
        "net.ipv4.ip_forward" = 1;
        "net.ipv6.conf.all.forwarding" = 1;
      };
      # networkd runs the rendered units alone; the test driver's own interface stays as it is.
      systemd.network.enable = true;
      networking.useDHCP = false;
      networking.firewall.enable = false;
      # chalkd loads the WireGuard's key as networkd's credential secret_<secret>.<key>; the check
      # sets the same credential.
      systemd.services.systemd-networkd.serviceConfig.SetCredential = [
        "secret_wireguard.private:kEzHb6sA8uRnl7Ilq3kqYD+3LP2WCLVsuELU5UPcB2w="
      ];
      # The status hook's sandbox asks for FRR's and Kea's groups, which the router image has and
      # this VM not.
      users.groups.frrvty = { };
      users.groups.kea = { };
      environment.systemPackages = [
        pkgs.nftables
        pkgs.iproute2
        pkgs.jool-cli
        pkgs.socat
        pkgs.util-linux
        pkgs.procps
        pkgs.jq
        pkgs.wireguard-tools
        pkgs.conntrack-tools
      ];
    };
  testScript = ''
    import datetime
    import json

    machine.wait_for_unit("multi-user.target")
    machine.wait_for_unit("systemd-networkd.service")

    def client(ns, link, address, gateway, family="-4"):
        machine.succeed(
            f"ip netns add {ns}",
            f"ip link add {link} type veth peer name eth0 netns {ns}",
            f"ip -n {ns} link set lo up",
            f"ip -n {ns} link set eth0 up",
            f"ip -n {ns} addr add {address} dev eth0 nodad",
            f"ip -n {ns} {family} route add default via {gateway}",
        )

    def connects(ns, target):
        return machine.execute(f"ip netns exec {ns} timeout 5 socat -u /dev/null TCP:{target}")[0] == 0

    # The clients and the server, each in a namespace of its own behind a link of the router.
    client("lan", "lan0", "192.0.2.2/24", "192.0.2.1")
    client("wan", "wan0", "203.0.113.2/24", "203.0.113.1")
    client("tenant", "ten0", "198.51.100.2/24", "198.51.100.1")
    client("v6", "v6c0", "2001:db8:64::2/64", "2001:db8:64::1", "-6")
    # The router at the far end of wanb0, which answers for the probe address 198.18.0.53.
    client("wanb", "wanb0", "100.66.0.2/24", "100.66.0.1")
    machine.succeed("ip -n wanb addr add 198.18.0.53/32 dev lo")
    machine.succeed("ip netns exec wan socat -u TCP-LISTEN:8080,fork,reuseaddr /dev/null >/dev/null 2>&1 &")
    machine.succeed("ip netns exec lan socat -u TCP-LISTEN:8080,fork,reuseaddr /dev/null >/dev/null 2>&1 &")
    machine.wait_until_succeeds("ip netns exec wan ss -ltn | grep -q :8080")
    # The site reaches the router over site0 and has a WireGuard link of its own, whose peer is
    # the router's wg0; it routes the WAN through the tunnel.
    client("site", "site0", "100.64.0.2/24", "100.64.0.1")
    machine.succeed(
        "echo IJ3mtgz9ddqkopx+TrwJJoiavzzRY4YbMUwgTS7QqVE= >/run/site.key",
        "ip -n site link add wg0 type wireguard",
        "ip netns exec site wg set wg0 private-key /run/site.key peer IiR6InJd9+V2gWJtftEQS49jwTv32ll5ueoS6N4vvBI= endpoint 100.64.0.1:51820 allowed-ips 10.99.0.0/24,203.0.113.0/24",
        "ip -n site addr add 10.99.0.2/24 dev wg0",
        "ip -n site link set wg0 up",
        "ip -n site route add 203.0.113.0/24 dev wg0",
    )
    machine.succeed("ip link add lldp0 type veth peer name lldp1")
    machine.succeed(
        "ip netns add peer",
        "ip link add sync0 type veth peer name eth0 netns peer",
        "ip -n peer addr add 100.65.0.2/30 dev eth0",
        "ip -n peer link set eth0 up",
    )

    with subtest("the rendered units, ruleset and NAT64"):
        machine.succeed(
            "mkdir -p /run/systemd/network && cp ${outputs}/networkd/* /run/systemd/network/",
            "networkctl reload",
            "${chalkos-router} firewall load ${outputs}/router-nftables/ruleset.nft ${outputs}/router-nftables/ruleset.nft",
            "mkdir -p ${joolDir} && cp ${outputs}/jool/* ${joolDir}/",
        )
        machine.wait_until_succeeds("ip -br addr show wan0 | grep -q 203.0.113.1")
        machine.wait_until_succeeds("ip -br addr show v6c0 | grep -q 2001:db8:64::1")
        machine.wait_until_succeeds("ip -d link show ten0 | grep -q 'vrf_slave'")
        machine.wait_until_succeeds("ip -br addr show wg0 | grep -q 10.99.0.1")
        machine.wait_until_succeeds("ip -br addr show vrrp4-1 | grep -q 192.0.2.254")
        machine.wait_until_succeeds("ip -br addr show vrrp4-2 | grep -q 198.51.100.254")
        machine.succeed(
            "mkdir -p /run/sysctl.d && cp ${outputs}/router-sysctl/* /run/sysctl.d/",
            "systemctl restart systemd-sysctl",
        )
        machine.succeed("PATH=${pkgs.jool-cli}/bin:$PATH ${chalkos-router} nat64 apply jool ${joolDir}")

    # The image's router-shaper.service, with its sandbox, redirects what arrives on wan0 to ifb-wan,
    # which networkd created with CAKE, as wan0 has CAKE for what it sends; the subtests after this
    # one forward through both.
    with subtest("CAKE on wan0 both ways, the download through its IFB device"):
        machine.succeed(
            "mkdir -p ${shaperDir} && cp ${outputs}/router-shaper/shaper.json ${shaperDir}/",
            "systemctl start router-shaper",
        )
        machine.wait_until_succeeds("tc filter show dev wan0 ingress | grep -q 'mirred (Egress Redirect to device ifb-wan)'", timeout=30)
        machine.succeed("tc qdisc show dev wan0 | grep -q 'qdisc cake cafe: root .*bandwidth 100Mbit'")
        machine.succeed("tc qdisc show dev ifb-wan | grep -q 'qdisc cake caff: root .*bandwidth 100Mbit'")
        sent = lambda: int(machine.succeed("cat /sys/class/net/ifb-wan/statistics/tx_packets"))
        before = sent()
        machine.execute("ip netns exec wan ping -c 20 -i 0.05 -W 1 203.0.113.1")
        assert sent() - before >= 20, f"ifb-wan sent {sent() - before} of 20 packets from the WAN"
        print(machine.succeed("${chalkos-router} diag shaper ${shaperDir}/shaper.json"))

    # The image's router-probe.service, with its sandbox, keeps wanb4 out of the set down of its table
    # while 198.18.0.53 answers through wanb0. Once it does not, as when it is gone or wanb0 is down,
    # a new connection that the PolicyRoute probed sends through wanb4 takes the main table, with
    # the mark of a connection no rule routed, and once it answers again, wanb4's table 200. One that
    # probed-tenant sends from ten0 takes the VRF's table 100, whose route through 203.0.113.3 the
    # test adds, also on the pass with the VRF's device, where the later rule of unprobed matches it
    # as well. Once the unit stops, its table is gone.
    with subtest("a probed next hop's new connections take the main table while it does not answer"):
        machine.succeed(
            "mkdir -p ${probeDir} && cp ${outputs}/router-probe/* ${probeDir}/",
            "systemctl start router-probe",
        )
        machine.wait_until_succeeds("nft list set inet router-probe down", timeout=30)
        machine.succeed("ip route get 198.18.0.53 | grep -q 'dev wanb0'", "ip route add 198.18.1.0/24 via 203.0.113.3 dev wan0 onlink table 100")

        def down(table):
            return machine.execute(f"nft list set inet router-probe down | grep -q 'elements = {{ {table} }}'")[0] == 0

        def mark(port, ns="lan"):
            machine.succeed(f"echo x | ip netns exec {ns} socat -u - UDP:198.18.1.1:9,sourceport={port}")
            return machine.succeed(f"conntrack -L -p udp --orig-dst 198.18.1.1 --sport {port} -o extended 2>/dev/null | grep -o 'mark=[0-9]*'").strip()

        machine.sleep(duration=datetime.timedelta(seconds=7))
        assert not down("0x000000c8"), "wanb4 is down while 198.18.0.53 answers"
        assert mark(41001) == "mark=200", "the PolicyRoute does not send a new connection through wanb4"
        assert (got := mark(41011, "tenant")) == "mark=200", f"probed-tenant sends a new connection with {got}, not through wanb4"
        machine.succeed("ip -n wanb addr del 198.18.0.53/32 dev lo")
        machine.wait_until_succeeds("nft list set inet router-probe down | grep -q 'elements = { 0x000000c8 }'", timeout=30)
        assert mark(41002) == "mark=2147483648", "a new connection of the PolicyRoute does not take the main table"
        assert (got := mark(41012, "tenant")) == "mark=2147483648", f"a new connection of probed-tenant takes {got}, not the VRF's table"
        machine.succeed("ip neigh show 203.0.113.3 dev wan0 | grep -q 203.0.113.3")
        machine.succeed("ip -n wanb addr add 198.18.0.53/32 dev lo")
        machine.wait_until_fails("nft list set inet router-probe down | grep -q elements", timeout=30)
        assert mark(41003) == "mark=200", "a new connection does not take wanb4 again"
        machine.succeed("ip link set wanb0 down")
        machine.wait_until_succeeds("nft list set inet router-probe down | grep -q 'elements = { 0x000000c8 }'", timeout=30)
        machine.succeed("ip link set wanb0 up")
        print(machine.succeed("journalctl -u router-probe --no-pager"))
        # Stopping the unit removes its table, so no next hop stays diverted.
        machine.succeed("systemctl stop router-probe")
        machine.fail("nft list table inet router-probe")
        machine.succeed("ip route del 198.18.1.0/24 table 100")

    with subtest("forwarding through the zone firewall"):
        assert connects("lan", "203.0.113.2:8080"), "the LAN does not reach the WAN"
        assert not connects("wan", "192.0.2.2:8080"), "the WAN reaches the LAN"

    with subtest("VRF separation"):
        # The VRF's table ends in unreachable defaults: the tenant reaches nothing of the main
        # table.
        assert not connects("tenant", "203.0.113.2:8080"), "the tenant reaches the WAN without a leak"
        machine.succeed(
            "ip route add 203.0.113.0/24 dev wan0 table 100",
            "ip route add 198.51.100.0/24 dev ten0",
        )
        assert connects("tenant", "203.0.113.2:8080"), "the tenant does not reach the WAN through the leak"

    # No vrrpd runs here, so the virtual routers' devices are up, as a master's are: a client that
    # routes through a virtual address reaches the WAN through the device, which is in its link's
    # zone, whose packets the strict reverse-path filter judges by the link's routes, and which
    # alone answers ARP for the virtual address.
    with subtest("a virtual router's address as the gateway"):
        machine.succeed("ip -n lan route replace default via 192.0.2.254", "ip -n tenant route replace default via 198.51.100.254")
        assert connects("lan", "203.0.113.2:8080"), "the LAN does not reach the WAN through its virtual router"
        assert connects("tenant", "203.0.113.2:8080"), "the tenant does not reach the WAN through its virtual router"
        replies = machine.succeed("ip netns exec lan ${pkgs.iputils}/bin/arping -c 3 -I eth0 192.0.2.254")
        lan0 = machine.succeed("cat /sys/class/net/lan0/address").strip().upper()
        assert "00:00:5E:00:01:01" in replies.upper() and lan0 not in replies.upper(), replies
        machine.succeed("ip -n lan route replace default via 192.0.2.1", "ip -n tenant route replace default via 198.51.100.1")

    with subtest("NAT64 from an IPv6 client to an IPv4 server"):
        machine.wait_until_succeeds("ip netns exec v6 timeout 5 socat -u /dev/null 'TCP:[64:ff9b::203.0.113.2]:8080'")
        # Jool's sessions, as the diagnostic shows them in the instance's namespace.
        sessions = machine.succeed("ip netns exec nat64-edge ${chalkos-router} diag nat64-sessions ${pkgs.jool-cli}/bin/jool edge")
        assert "203.0.113.2" in sessions, sessions

    with subtest("WireGuard from a site to the WAN"):
        machine.wait_until_succeeds("ip netns exec site timeout 5 socat -u /dev/null TCP:203.0.113.2:8080")
        # The router's wg0 holds the peer and its handshake, and wg shows no private key.
        shown = machine.succeed("wg show wg0")
        assert "AOqWqVnIeuvEUWmQjwDYLah+JFbfPm6eFtQIoPJgp34=" in shown and "latest handshake" in shown, shown
        assert "kEzHb6sA8uRnl7Ilq3kqYD" not in shown, shown

    # The image's conntrackd.service runs the rendered config, and the peer's conntrackd, in a
    # namespace of its own with a connection table of its own, which nftables' conntrack hook
    # enables there, writes the router's forwarded connections into it. A connection the peer's
    # table gains reaches the router's.
    with subtest("conntrackd synchronises the forwarded connections with the peer"):
        machine.wait_until_succeeds("ip -br addr show sync0 | grep -q 100.65.0.1")
        machine.succeed(
            "ip netns exec peer nft 'add table inet t; add chain inet t c { type filter hook prerouting priority 0; }; add rule inet t c ct state new accept'",
            "mkdir -p ${conntrackdDir} && cp ${outputs}/conntrackd/conntrackd.conf ${conntrackdDir}/",
            "systemctl start conntrackd.service",
            "systemd-run --unit peer-conntrackd -p RuntimeDirectory=peer-conntrackd ip netns exec peer ${pkgs.conntrack-tools}/bin/conntrackd -C ${peerConntrackd}",
        )
        machine.wait_until_succeeds("test -S /run/conntrackd/ctl && test -S /run/peer-conntrackd/ctl", timeout=30)
        assert connects("lan", "203.0.113.2:8080"), "the LAN does not reach the WAN"
        machine.wait_until_succeeds("ip netns exec peer ${pkgs.conntrack-tools}/bin/conntrack -L -p tcp --orig-dst 203.0.113.2 --dport 8080 2>/dev/null | grep -q 'src=192.0.2.2'", timeout=30)
        machine.succeed("ip netns exec peer ${pkgs.conntrack-tools}/bin/conntrack -I -p tcp -s 198.18.0.1 -d 198.18.0.2 --sport 40000 --dport 443 --state ESTABLISHED -u ASSURED -t 600")
        machine.wait_until_succeeds("${pkgs.conntrack-tools}/bin/conntrack -L -p tcp --orig-src 198.18.0.1 --dport 443 2>/dev/null | grep -q 'dst=198.18.0.2'", timeout=30)

    with subtest("the status hook's NAT64 block"):
        # FRR runs on no VM here: the BGP block is unknown, the NAT64 block holds the session above.
        out = machine.succeed("${runHook}")
        blocks = json.loads(out)["run"]["facts"]["blocks"]
        nat64 = [b for b in blocks if b["line"] == "nat64:"]
        assert nat64, out
        rows = nat64[0]["table"]["rows"]
        assert rows[0][0] == "edge" and int(rows[0][1]) >= 1, out

    with subtest("the status hook's LLDP block"):
        machine.wait_until_succeeds("networkctl lldp lldp1 | grep -q lldp0")
        out = machine.succeed("${runHook}")
        blocks = json.loads(out)["run"]["facts"]["blocks"]
        lldp = [b for b in blocks if b["line"] == "lldp:"]
        assert lldp, out
        assert lldp[0]["table"]["rows"][0][:3] == ["lldp1", "machine", "lldp0"], out

    # A delivery without the Shaper takes ifb-wan out of networkd's units: router-vrf unshapes wan0,
    # its redirect and its CAKE, and then removes the device, before router-shaper may run again. It
    # leaves ifb-foreign, which has no Shaper's CAKE.
    with subtest("router-vrf unshapes the link of a Shaper's device before it removes the device"):
        machine.succeed(
            "systemctl stop router-shaper",
            "ip link add ifb-foreign type ifb",
            "mkdir -p /run/netdev-kept && cp ${outputs}/networkd/*.netdev /run/netdev-kept/ && rm /run/netdev-kept/00-ifb-wan.netdev",
            "${chalkos-router} vrf prune /run/netdev-kept",
        )
        machine.fail("tc filter show dev wan0 ingress | grep -q mirred")
        machine.fail("ip link show dev ifb-wan")
        machine.fail("tc qdisc show dev wan0 | grep -q 'qdisc cake'")
        machine.succeed("ip link show dev ifb-foreign")

    # Without a Shaper, router-shaper removes the redirect it left on wan0, and wan0's CAKE, which
    # networkd keeps once [CAKE] goes from the unit.
    with subtest("router-shaper removes the redirect of a link no longer shaped"):
        machine.succeed("networkctl reload", "networkctl reconfigure wan0")
        machine.wait_until_succeeds("ip link show dev ifb-wan up")
        machine.wait_until_succeeds("tc qdisc show dev wan0 | grep -q 'qdisc cake'", timeout=30)
        machine.succeed("systemctl start router-shaper")
        machine.wait_until_succeeds("tc filter show dev wan0 ingress | grep -q mirred", timeout=30)
        machine.succeed("rm ${shaperDir}/shaper.json", "systemctl restart router-shaper")
        machine.wait_until_fails("tc filter show dev wan0 ingress | grep -q mirred", timeout=30)
        machine.wait_until_fails("tc qdisc show dev wan0 | grep -q 'qdisc cake'", timeout=30)
  '';
}
