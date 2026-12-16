# The VM check dhcp: Kea's DHCPv4 and DHCPv6 servers on the configs the dhcp and dhcp6 examples
# render (modules/router/tests), those of the default VRF and those of the VRFs guest and access,
# with their sockets bound to their VRF's device as their units bind them, behind the dhcp6
# example's firewall. Clients run in network namespaces: busybox's udhcpc on lan0 and on vlan20, in
# guest, and dhcpcd on lan0 and, as a home router, on cust0, in access. The clients get their pools'
# addresses, reservations, options and boot files; the home router's delegated prefix is recorded by
# chalkos-router-dhcp6-pd and routed in access's table by chalkos-router dhcp6 routes, and its
# release removes both; chalkos-router diag dhcp-leases lists the leases of every VRF, which a
# restart of the servers keeps; and the firewall without DHCPv6's opening answers no DHCPv6 client.
#
# Then the dhcp-relay example's dnsmasq relays, of the default VRF and of the VRF guest, bound as
# their units bind them, relay a client's DHCPv4 and DHCPv6 requests on lan0 and another client's
# DHCPv4 requests on vlan20 to central Kea servers in a namespace of their own, whichever relay
# starts first, behind the example's firewall; behind the firewall of the none example, which opens
# no relay's ports, the clients get nothing.
#
# Last, a DHCPv4 server of a VRF whose gate names a virtual router's device runs, as chalkos-router
# services runs it, only while that device is up, as vrrpd keeps a master's, and chalkos-router vrrp
# watch has it follow each change.
{
  pkgs,
  lib,
}:
let
  kea = pkgs.callPackage ../../packages/kea.nix { };
  chalkos-router = pkgs.callPackage ../../packages/chalkos-router.nix { };
  tests = ../../../modules/router/tests;
  # The hook as the image links it: chalkos-router under the name it runs the hook by.
  pdHook = pkgs.runCommand "chalkos-router-dhcp6-pd" { } ''
    mkdir -p $out/bin
    ln -s ${lib.getExe chalkos-router} $out/bin/chalkos-router-dhcp6-pd
  '';
  # The configs' directory, as the output kea's.
  dir = "/run/kea-test";
  records = "/var/lib/router-dhcp6-pd/records";
  # The configs' directory of the gated server's output.
  gated = "/run/kea-gated";
  # The dhcp6 example's configs with the hook of this check in place of the golden files', whose
  # store path has its hash written as e's.
  kea6Configs = pkgs.runCommand "kea-dhcp6" { nativeBuildInputs = [ pkgs.jq ]; } ''
    mkdir $out
    for f in ${tests}/dhcp6/kea/*.json; do
      jq --arg hook ${pdHook}/bin/chalkos-router-dhcp6-pd \
        '(.Dhcp6["hooks-libraries"][] | select(.library == "libdhcp_run_script.so") | .parameters.name) = $hook' \
        "$f" >$out/$(basename "$f")
    done
  '';
  # What udhcpc got: its address, gateway, DNS server, domain, search domain, host name, boot
  # server and boot file.
  bound4 = pkgs.writeShellScript "bound4" ''
    [ "$1" = bound ] || exit 0
    echo "ip=$ip router=$router dns=$dns domain=$domain search=$search hostname=$hostname siaddr=$siaddr boot_file=$boot_file"
  '';
  # What dhcpcd got: its DNS servers and search domains.
  bound6 = pkgs.writeShellScript "bound6" ''
    case $reason in BOUND6 | REBIND6 | RENEW6) ;; *) exit 0 ;; esac
    echo "dns=$new_dhcp6_name_servers search=$new_dhcp6_domain_search" >/tmp/bound6
  '';
  # The central servers the relays relay to: Kea's DHCPv4 server on UDP sockets, as relayed
  # requests come by unicast, and its DHCPv6 server on s0's address, which the relays send to.
  central4 = pkgs.writeText "central-dhcp4.json" (
    builtins.toJSON {
      Dhcp4 = {
        interfaces-config = {
          interfaces = [
            "s0"
            "s1"
          ];
          dhcp-socket-type = "udp";
        };
        lease-database = {
          type = "memfile";
          persist = false;
        };
        subnet4 = [
          {
            id = 1;
            subnet = "192.0.2.0/24";
            pools = [ { pool = "192.0.2.100 - 192.0.2.199"; } ];
          }
          {
            id = 2;
            subnet = "198.51.100.0/24";
            pools = [ { pool = "198.51.100.100 - 198.51.100.199"; } ];
          }
        ];
      };
    }
  );
  central6 = pkgs.writeText "central-dhcp6.json" (
    builtins.toJSON {
      Dhcp6 = {
        interfaces-config.interfaces = [ "s0/2001:db8:ff::53" ];
        lease-database = {
          type = "memfile";
          persist = false;
        };
        subnet6 = [
          {
            id = 1;
            subnet = "2001:db8:1::/64";
            pools = [ { pool = "2001:db8:1::100 - 2001:db8:1::1ff"; } ];
          }
        ];
      };
    }
  );
  scaleConfig = pkgs.writeTextDir "kea-dhcp6.json" (
    builtins.toJSON {
      Dhcp6.subnet6 = [
        {
          interface = "pd0";
          pd-pools = [
            {
              prefix = "2001:db8:abcd::";
              prefix-len = 48;
              delegated-len = 64;
            }
          ];
        }
      ];
    }
  );
  scaleRecords = pkgs.writeText "pd-records.py" ''
    import sys
    import time

    record = f"{sys.argv[1]} {int(time.time()) + 3600}"
    for i in range(65536):
        with open(f"${records}/pd0_2001:db8:abcd:{i:x}::_64", "w") as f:
            f.write(record)
  '';
  relayConfigs = "${tests}/dhcp-relay/dhcp-relay";
  # The DHCPv6 servers' hook path, as their units set it.
  hookPath = "-E KEA_HOOK_SCRIPTS_PATH=${pdHook}/bin";
in
pkgs.testers.runNixOSTest {
  name = "chalkos-router-dhcp";
  nodes.machine = {
    environment.systemPackages = [
      chalkos-router
      pkgs.dhcpcd
      pkgs.nftables
    ];
    networking.dhcpcd.enable = false;
    # The router's own firewall in place of NixOS's.
    networking.firewall.enable = false;
    # No network of the test driver's, whose eth1 would hold an address of the dhcp6 example's
    # 2001:db8:1::/64.
    virtualisation.vlans = [ ];
    virtualisation.memorySize = 1536;
    # Last, a DHCPv4 server of the VRF gated runs as router-dhcp runs it, through chalkos-router
    # services, with a gate that names the device of a virtual router: kea-dhcp4@ stands in for
    # the image's server, router-dhcp and router-dhcp6-routes for its units, and router-vrrp-roles
    # reloads router-dhcp as the image's does.
    systemd.services =
      let
        reconcile = "${lib.getExe chalkos-router} services kea ${gated}";
      in
      {
        "kea-dhcp4@".serviceConfig = {
          ExecStart = "${pkgs.coreutils}/bin/sleep infinity";
          ExecReload = "${pkgs.coreutils}/bin/true";
        };
        router-dhcp.serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          ExecStart = reconcile;
          ExecReload = reconcile;
        };
        router-dhcp6-routes.serviceConfig = {
          Type = "oneshot";
          ExecStart = "${pkgs.coreutils}/bin/true";
        };
        router-vrrp-roles.serviceConfig.ExecStart = "${lib.getExe chalkos-router} vrrp watch ${gated} router-dhcp.service";
      };
  };
  testScript = ''
    def ns(name, command):
        return f"ip netns exec {name} {command}"

    # start_kea starts the server of the config <stem>.json, bound to the VRF's device as
    # kea-<family>@<vrf>.service is, and waits for its control socket.
    def start_kea(stem, vrf=None, env=""):
        family = stem.split("-")[1]
        bind = f"-p BindNetworkInterface={vrf}" if vrf else ""
        machine.succeed(f"systemd-run --unit {stem} {bind} -E KEA_LOCKFILE_DIR=none {env} ${kea}/bin/kea-{family} -c ${dir}/{stem}.json")
        machine.wait_until_succeeds(f"test -S /run/kea/{stem.removeprefix('kea-')}.sock", timeout=30)

    def start_all_kea():
        start_kea("kea-dhcp4")
        start_kea("kea-dhcp4-guest", "guest")
        start_kea("kea-dhcp6", env="${hookPath}")
        start_kea("kea-dhcp6-access", "access", "${hookPath}")

    def lease4(link, mac, options=""):
        machine.succeed(ns("pc", f"ip link set eth0 address {mac}"))
        return machine.succeed(ns("pc", f"${pkgs.busybox}/bin/busybox udhcpc -i {link} -n -q -f -s ${bound4} -t 5 -T 1 -O search {options} 2>/dev/null")).strip()

    def lease6():
        machine.execute(ns("pc", "timeout 15 dhcpcd -f /tmp/pc.conf -c ${bound6} -B -1 -6 eth0"))

    def got(value, want, what):
        assert value == want, f"{what}: got '{value}', not '{want}'"

    machine.wait_for_unit("multi-user.target")

    with subtest("the links, the VRFs, the configs and the firewall"):
        machine.succeed(
            "ip netns add pc",
            "ip netns add cpe",
            "ip link add guest type vrf table 300",
            "ip link add access type vrf table 500",
            "ip link add lan0 type veth peer name eth0 netns pc",
            "ip link add cust0 type veth peer name eth0 netns cpe",
            "ip link add link lan0 name vlan20 type vlan id 20",
            "ip link set vlan20 master guest",
            "ip link set cust0 master access",
            "ip addr add 192.0.2.1/24 dev lan0",
            "ip addr add 2001:db8:1::1/64 dev lan0 nodad",
            "ip addr add 198.51.100.1/24 dev vlan20",
            "ip addr add 2001:db8:2::1/64 dev cust0 nodad",
            "for l in guest access lan0 vlan20 cust0; do ip link set $l up; done",
            ns("pc", "ip link add link eth0 name eth0.20 type vlan id 20"),
            ns("pc", "sh -c 'for l in lo eth0 eth0.20; do ip link set $l up; done'"),
            ns("cpe", "sh -c 'for l in lo eth0; do ip link set $l up; done'"),
            "mkdir -p ${dir} /run/kea /var/lib/kea ${records} ${records}.new /var/run/dhcpcd /var/db/dhcpcd /var/lib/dhcpcd",
            "chmod 0750 /run/kea /var/lib/kea",
            "chmod 0700 ${records}.new",
            "install -m 644 ${tests}/dhcp/kea/*.json ${kea6Configs}/*.json ${dir}",
            "nft -f ${tests}/dhcp6/router-nftables/ruleset.nft",
            "printf 'ipv6only\\nnoipv6rs\\npersistent\\nduid ll\\noption dhcp6_name_servers, dhcp6_domain_search\\ninterface eth0\\n  ia_na 1\\n' >/tmp/pc.conf",
            "printf 'ipv6only\\nnoipv6rs\\npersistent\\nduid ll\\ninterface eth0\\n  ia_pd 2 -\\n' >/tmp/cpe.conf",
        )
        # The DHCPv6 servers bind the links' link-local addresses, once they are no longer
        # tentative.
        machine.wait_until_succeeds("test -z \"$(ip -6 addr show tentative)\"", timeout=30)
        start_all_kea()

    pool = "ip=192.0.2.100 router=192.0.2.1 dns=192.0.2.1 domain=lan.example.org search=lan.example.org"

    with subtest("DHCPv4: a pool, a reservation, boot files and the VRF guest's subnet"):
        got(lease4("eth0", "52:54:00:aa:bb:cc"), f"{pool} hostname= siaddr= boot_file=", "a client of the pool")
        got(lease4("eth0", "52:54:00:12:34:56"), "ip=192.0.2.10 router=192.0.2.1 dns=192.0.2.1 domain=lan.example.org search=lan.example.org hostname=printer siaddr= boot_file=", "the printer")
        got(lease4("eth0", "52:54:00:aa:bb:cc", "-x 0x5d:0000"), f"{pool} hostname= siaddr=192.0.2.5 boot_file=undionly.kpxe", "a BIOS client")
        got(lease4("eth0", "52:54:00:aa:bb:cc", "-x 0x5d:0007"), f"{pool} hostname= siaddr=192.0.2.5 boot_file=ipxe.efi", "a UEFI client")
        got(lease4("eth0", "52:54:00:aa:bb:cc", "-x 0x5d:0007 -x 0x4d:69505845"), f"{pool} hostname= siaddr=192.0.2.5 boot_file=http://192.0.2.5/boot.ipxe", "iPXE on UEFI")
        got(lease4("eth0.20", "52:54:00:aa:bb:cc").split(" hostname=")[0], "ip=198.51.100.10 router=198.51.100.1 dns=198.51.100.1 domain= search=", "a client of the guests' VLAN")

    with subtest("DHCPv6: a reservation and its options"):
        machine.succeed(ns("pc", "ip link set eth0 address 52:54:00:12:34:56"))
        lease6()
        machine.succeed(ns("pc", "ip -6 addr show dev eth0 | grep -q 'inet6 2001:db8:1::10/128'"))
        got(machine.succeed("cat /tmp/bound6").strip(), "dns=2001:db8:1::1 search=lan.example.org", "the printer's options")

    with subtest("a delegated prefix is recorded and routed in its VRF until its release"):
        machine.succeed("rm -f /var/lib/dhcpcd/*")
        machine.succeed("systemd-run --unit cpe -p NetworkNamespacePath=/run/netns/cpe dhcpcd -f /tmp/cpe.conf -B -6 eth0")
        record = "${records}/cust0_2001:db8:100::_56"
        machine.wait_until_succeeds(f"test -e {record}", timeout=30)
        cpe = machine.succeed(ns("cpe", "ip -6 -o addr show dev eth0 scope link | awk '{print $4}' | cut -d/ -f1")).strip()
        got(machine.succeed(f"cut -d' ' -f1 {record}").strip(), cpe, "the record's next hop")
        machine.succeed(
            "ip -6 route replace 2001:db8:100::/56 dev lo table 501 proto 65",
            "ip -6 route replace 2001:db8:100::/56 dev lo table 502 proto static",
            "chalkos-router dhcp6 routes ${dir}",
            "ip -6 route show table 502 proto static | grep -q '^2001:db8:100::/56 '",
        )
        got(machine.succeed("ip -6 route show table all proto 65 | grep -c '^2001:db8:100::/56 '").strip(), "1", "routes across VRFs")
        machine.succeed(f"ip -6 route show table 500 proto 65 | grep -q '^2001:db8:100::/56 via {cpe} dev cust0 '")
        machine.succeed(ns("cpe", "dhcpcd -6 -k eth0"))
        machine.wait_until_succeeds(f"test ! -e {record}", timeout=30)
        machine.succeed("chalkos-router dhcp6 routes ${dir}")
        got(machine.succeed("ip -6 route show table 500 proto 65").strip(), "", "the routes after the release")

    with subtest("Kea logs the record path when release cannot remove it"):
        machine.succeed("systemd-run --unit cpe-retry -p NetworkNamespacePath=/run/netns/cpe dhcpcd -f /tmp/cpe.conf -B -6 eth0")
        machine.wait_until_succeeds(f"test -f {record}", timeout=30)
        machine.succeed(f"mv {record} /tmp/saved-pd-record && mkdir {record} && touch {record}/busy")
        machine.succeed(ns("cpe", "dhcpcd -6 -k eth0"))
        machine.wait_until_succeeds(
            f"journalctl -u kea-dhcp6-access.service -o cat | grep -F 'chalkos-router-dhcp6-pd: lease6_release: remove {record}:'",
            timeout=30,
        )
        machine.succeed(f"unlink {record}/busy && rmdir {record}")

    printer4 = "default\toffice\t192.0.2.10\t52:54:00:12:34:56\tprinter"
    guest4 = "guest\tguests\t198.51.100.10\t52:54:00:aa:bb:cc\t-"
    printer6 = "default\toffice6\t2001:db8:1::10\t52:54:00:12:34:56\tprinter"

    def listed(args):
        return machine.succeed(f"chalkos-router diag dhcp-leases {args} | tail -n +2 | cut -f 1-5").strip()

    def leases_listed(when):
        got(listed("--subnet=office --mac=52:54:00:12:34:56"), printer4, f"the printer's DHCPv4 lease {when}")
        got(listed("--subnet=guests"), guest4, f"the guest's DHCPv4 lease {when}")
        got(listed("--subnet=office6"), printer6, f"the printer's DHCPv6 lease {when}")

    with subtest("chalkos-router diag dhcp-leases lists every VRF's leases, which a restart keeps"):
        leases_listed("")
        machine.succeed("systemctl stop kea-dhcp4 kea-dhcp4-guest kea-dhcp6 kea-dhcp6-access")
        start_all_kea()
        leases_listed("after a restart")

    with subtest("the firewall without DHCPv6's opening answers no DHCPv6 client"):
        machine.succeed("nft -f ${tests}/dhcp/router-nftables/ruleset.nft")
        machine.succeed(ns("pc", "ip -6 addr flush dev eth0 scope global"), "rm -f /var/lib/dhcpcd/*")
        lease6()
        machine.fail(ns("pc", "ip -6 addr show dev eth0 | grep -q 'inet6 2001:db8:'"))

    with subtest("the relays of the default VRF and of guest relay to the central servers"):
        machine.succeed(
            "systemctl stop kea-dhcp4 kea-dhcp4-guest kea-dhcp6 kea-dhcp6-access",
            "ip link del lan0",
            "ip link del cust0",
            "ip netns del pc",
            "ip netns del cpe",
            "sysctl -w net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1",
            "ip netns add client",
            "ip netns add guestclient",
            "ip netns add server",
            "ip link add lan0 type veth peer name eth0 netns client",
            "ip link add vlan20 type veth peer name eth0 netns guestclient",
            "ip link add wan0 type veth peer name s0 netns server",
            "ip link add vlan30 type veth peer name s1 netns server",
            "ip link set vlan20 master guest",
            "ip link set vlan30 master guest",
            "ip addr add 192.0.2.1/24 dev lan0",
            "ip addr add 2001:db8:1::1/64 dev lan0 nodad",
            "ip addr add 198.51.100.1/24 dev vlan20",
            "ip addr add 203.0.113.2/25 dev wan0",
            "ip addr add 2001:db8:ff::2/64 dev wan0 nodad",
            "ip addr add 203.0.113.130/25 dev vlan30",
            "for l in lan0 vlan20 wan0 vlan30; do ip link set $l up; done",
            ns("client", "sh -c 'for l in lo eth0; do ip link set $l up; done'"),
            ns("guestclient", "sh -c 'for l in lo eth0; do ip link set $l up; done'"),
            ns("server", "ip addr add 203.0.113.53/25 dev s0"),
            ns("server", "ip addr add 2001:db8:ff::53/64 dev s0 nodad"),
            ns("server", "ip addr add 203.0.113.154/25 dev s1"),
            ns("server", "sh -c 'for l in lo s0 s1; do ip link set $l up; done'"),
            ns("server", "ip route add 192.0.2.0/24 via 203.0.113.2"),
            ns("server", "ip -6 route add 2001:db8:1::/64 via 2001:db8:ff::2"),
            ns("server", "ip route add 198.51.100.0/24 via 203.0.113.130"),
            "mkdir -p /run/dhcp-relay",
            "install -m 644 ${relayConfigs}/*.conf /run/dhcp-relay",
            "nft -f ${tests}/dhcp-relay/router-nftables/ruleset.nft",
            "printf 'ipv6only\\nnoipv6rs\\nduid ll\\ninterface eth0\\n  ia_na 1\\n' >/tmp/client.conf",
        )
        machine.wait_until_succeeds("test -z \"$(ip -6 addr show tentative)\" && test -z \"$(ip netns exec server ip -6 addr show tentative)\"", timeout=30)
        for family, config in [("dhcp4", "${central4}"), ("dhcp6", "${central6}")]:
            machine.succeed(f"systemd-run --unit central-{family} -p NetworkNamespacePath=/run/netns/server -E KEA_LOCKFILE_DIR=none -E KEA_PIDFILE_DIR=/tmp ${kea}/bin/kea-{family} -c {config}")

    # relays starts the relays in the order given, the guest's bound to its VRF's device as
    # dnsmasq-relay@guest.service is, and checks that both run beside each other.
    def relays(order):
        machine.execute("systemctl stop relay relay-guest")
        for r in order:
            unit, conf, bind = ("relay", "dnsmasq-relay", "") if r == "default" else ("relay-guest", "dnsmasq-relay-guest", "-p BindNetworkInterface=guest")
            machine.succeed(f"systemd-run --unit {unit} {bind} ${pkgs.dnsmasq}/bin/dnsmasq --keep-in-foreground --log-facility=- --pid-file= --user=root --conf-file=/run/dhcp-relay/{conf}.conf")
            machine.wait_until_succeeds(f"systemctl is-active {unit}", timeout=10)
        machine.succeed("systemctl is-active relay relay-guest")

    # relayed are the addresses the clients take through the relays: the client's on lan0 of both
    # families and the guest client's on vlan20.
    def relayed():
        machine.succeed(ns("client", "ip addr flush dev eth0 scope global"), "rm -f /var/lib/dhcpcd/*")
        v4 = machine.succeed(ns("client", "${pkgs.busybox}/bin/busybox udhcpc -i eth0 -n -q -f -s ${bound4} -t 4 -T 1 2>/dev/null || true")).strip()
        machine.execute(ns("client", "timeout 10 dhcpcd -f /tmp/client.conf -c /bin/true -B -1 -6 eth0"))
        v6 = machine.succeed(ns("client", "ip -6 -o addr show dev eth0 scope global | awk '{print $4}'")).strip()
        guest = machine.succeed(ns("guestclient", "${pkgs.busybox}/bin/busybox udhcpc -i eth0 -n -q -f -s ${bound4} -t 4 -T 1 2>/dev/null || true")).strip()
        return v4.split(" ")[0], v6, guest.split(" ")[0]

    for order in [["default", "guest"], ["guest", "default"]]:
        with subtest(f"relays started {' then '.join(order)}"):
            relays(order)
            v4, v6, guest = relayed()
            assert v4.startswith("ip=192.0.2.1") and v4 != "ip=192.0.2.1", f"the client on lan0 took {v4!r} through the relay"
            assert v6.startswith("2001:db8:1::1") and v6.endswith("/128"), f"the client on lan0 took {v6!r} through the relay"
            assert guest.startswith("ip=198.51.100.1") and guest != "ip=198.51.100.1", f"the client on vlan20 took {guest!r} through the VRF's relay"

    with subtest("the firewall without the relays' openings relays nothing"):
        machine.succeed("nft -f ${tests}/none/router-nftables/ruleset.nft")
        leases = relayed()
        assert leases == ("", "", ""), f"the clients took {leases} through a firewall without the relays' openings"

    # vrrpd holds a backup's devices down and lets a master's up, as ip link set protodown does
    # here: router-dhcp runs the gated server only while vrrp4-9 is up, and router-vrrp-roles has
    # it look again on each change.
    with subtest("a gated server runs on its virtual router's master alone"):
        machine.succeed(
            "ip link add gated type vrf table 700 && ip link set gated up",
            "ip link add lan9 type dummy && ip link set lan9 master gated && ip link set lan9 up",
            "ip link add vrrp4-9 link lan9 address 00:00:5e:00:01:09 type macvlan mode bridge",
            "ip link set vrrp4-9 protodown on && ip link set vrrp4-9 up",
            "mkdir -p ${gated}",
            "echo '{\"Dhcp4\": {\"interfaces-config\": {\"interfaces\": [\"lan9\"]}}}' >${gated}/kea-dhcp4-gated.json",
            "echo vrrp4-9 >${gated}/kea-dhcp4-gated.vrrp",
            "systemctl start router-dhcp router-vrrp-roles",
        )
        machine.fail("systemctl is-active kea-dhcp4@gated.service")
        machine.succeed("ip link set vrrp4-9 protodown off")
        machine.wait_until_succeeds("systemctl is-active kea-dhcp4@gated.service", timeout=30)
        machine.succeed("ip link set vrrp4-9 protodown on")
        machine.wait_until_fails("systemctl is-active kea-dhcp4@gated.service", timeout=30)

    with subtest("the full delegation range fits the route service timeout"):
        machine.succeed(
            "ip netns add scale",
            ns("scale", "ip link add pd0 type dummy"),
            ns("scale", "ip link set pd0 up"),
            ns("scale", "ip -6 addr add fe80::1/64 dev pd0 nodad"),
            "mount -t tmpfs -o mode=0755 tmpfs ${records}",
        )
        for phase, gateway in [("populate", "fe80::2"), ("unchanged", "fe80::2"), ("churn", "fe80::3")]:
            if phase != "unchanged":
                machine.succeed(f"${pkgs.python3}/bin/python ${scaleRecords} {gateway}")
            machine.succeed(ns("scale", "timeout 30s chalkos-router dhcp6 routes ${scaleConfig}"))
            count = machine.succeed(ns("scale", f"ip -6 route show proto 65 | grep -c 'via {gateway} dev pd0 '"))
            got(count.strip(), "65536", phase)
  '';
}
