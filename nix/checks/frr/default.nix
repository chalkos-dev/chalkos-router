# The VM check frr runs the FRR units of nixosModules.frr. The VM has no /bin/sh, because FRR's own
# scripts and watchfrr would need it. The check covers:
#
# - Reloads. FRR starts with one config of pkg/frr/testdata, and chalkos-router-frr reload applies
#   another in one pass. The running config must then be the same as after a start with the second
#   config, and another reload must have nothing to do.
# - VRRP. FRR runs a virtual router on a dummy link and is master for both address families. The hold
#   of a reboot and the VRRP hold both shut it down until they end. Its show vrrp json is the
#   recording for the status tests.
# - Crashes. FRR has a BGP session with a password to a peer in a namespace. After bgpd or zebra is
#   killed, systemd must start the daemons again, and the session, its route and a static route must
#   come back. zebra's clients stop with it.
# - Route sources. A reload sets the source address of BGP's routes through a route-map once a link has
#   the address, and removes it again. The frr effect's probe and a start wait for the address.
# - localAS. A router of another AS shows the peer the AS it expects. Only that AS may appear in the
#   paths between the two.
# - OSPF. FRR forms OSPFv2 and OSPFv3 adjacencies with keys and installs the routes it learns. It
#   announces its kernel's routes and a default route, with the highest cost during the hold of a
#   reboot. It also forms adjacencies in a VRF.
{
  pkgs,
  lib,
  chalkosLib,
}:
let
  frr = pkgs.callPackage ../../packages/frr.nix { };
  reload = "${
    lib.getExe (pkgs.callPackage ../../packages/chalkos-router-frr.nix { })
  } reload -vtysh vtysh";
  # Each daemon has its own unit, which loads its config before it becomes active.
  daemons = [
    "mgmtd"
    "zebra"
    "staticd"
    "bfdd"
    "bgpd"
    "ospfd"
    "ospf6d"
    "vrrpd"
  ];
  # The rendered config, from which frr.service fills in its own.
  rendered = "/run/frr-test/frr.conf";
  # The frr effect's readiness probe. Its argument is the rendered config's directory.
  sourcesReady = "${
    lib.getExe (pkgs.callPackage ../../packages/chalkos-router.nix { })
  } frr sources-ready";
  # The config of the crash test: a peer group with a password from a credential, a session with the
  # peer and a static route.
  crash = pkgs.writeText "crash.conf" ''
    frr defaults traditional
    log syslog informational
    ip route 203.0.113.0/24 blackhole
    router bgp 65001
     bgp router-id 192.0.2.1
     no bgp ebgp-requires-policy
     neighbor peer-fabric peer-group
     neighbor peer-fabric remote-as 65002
     neighbor peer-fabric password @secret_bgp.fabric@
     neighbor peer-fabric timers connect 1
     neighbor 192.0.2.2 peer-group peer-fabric
    exit
  '';
  # The session with the peer as the renderer writes it, without and with the source address on src0
  # for BGP's IPv4 routes.
  routed = ''
    frr defaults traditional
    log syslog informational
    route-map accept-all permit 10
    exit
    router bgp 65001
     bgp router-id 192.0.2.1
     no bgp default ipv4-unicast
     neighbor peer-fabric peer-group
     neighbor peer-fabric remote-as 65002
     neighbor peer-fabric password @secret_bgp.fabric@
     neighbor peer-fabric timers connect 1
     neighbor 192.0.2.2 peer-group peer-fabric
     address-family ipv4 unicast
      neighbor peer-fabric activate
      neighbor peer-fabric route-map accept-all in
      neighbor peer-fabric route-map accept-all out
     exit-address-family
    exit
  '';
  unsourced = pkgs.writeText "unsourced.conf" routed;
  sourced = pkgs.writeText "sourced.conf" (
    routed
    + ''
      route-map src-default-ipv4 permit 10
       set src 192.0.2.100
      exit
      ip protocol bgp route-map src-default-ipv4
    ''
  );
  # The session with the peer from a router of AS 65003. It shows the peer AS 65001, which the peer
  # expects, and announces veth0's prefix.
  shown = pkgs.writeText "shown.conf" (
    builtins.replaceStrings
      [
        "router bgp 65001\n"
        " neighbor peer-fabric remote-as 65002\n"
        "  neighbor peer-fabric activate\n"
      ]
      [
        "router bgp 65003\n"
        " neighbor peer-fabric remote-as 65002\n neighbor peer-fabric local-as 65001 no-prepend replace-as\n"
        "  network 192.0.2.0/24\n  neighbor peer-fabric activate\n"
      ]
      routed
  );
  # The peer runs its own zebra and bgpd in a network namespace and announces a prefix.
  peer = pkgs.writeText "peer.conf" ''
    frr defaults traditional
    hostname peer
    router bgp 65002
     bgp router-id 192.0.2.2
     no bgp ebgp-requires-policy
     no bgp network import-check
     neighbor 192.0.2.1 remote-as 65001
     neighbor 192.0.2.1 password example-password
     neighbor 192.0.2.1 timers connect 1
     address-family ipv4 unicast
      network 198.51.100.0/24
     exit-address-family
    exit
  '';
  # OSPF on veth0 with a key from a credential. The peer uses the same key and announces the
  # prefixes of its link lan.
  ospfInterface = name: key: ''
    interface ${name}
     ip ospf area 0.0.0.0
     ip ospf network point-to-point
     ip ospf authentication message-digest
     ip ospf message-digest-key 1 md5 ${key}
     ipv6 ospf6 area 0.0.0.0
     ipv6 ospf6 network point-to-point
     ipv6 ospf6 authentication key-id 1 hash-algo hmac-sha-256 key ${key}
    exit
  '';
  # The OSPFv2 and OSPFv3 instances of a VRF with additional lines. vrf is " vrf <name>", or "" for
  # the default VRF.
  ospfRouters = vrf: id: lines: ''
    router ospf${vrf}
     ospf router-id ${id}
    ${lines}exit
    router ospf6${vrf}
     ospf6 router-id ${id}
    ${lines}exit
  '';
  # The node announces its kernel's routes and a default route, in the default VRF and in tenant.
  announce = " redistribute kernel\n default-information originate always\n";
  adjacency = pkgs.writeText "adjacency.conf" (
    "frr defaults traditional\nlog syslog informational\n"
    + ospfInterface "veth0" "@secret_ospf.core@"
    + ospfRouters "" "192.0.2.1" announce
  );
  # Adds an instance for the VRF tenant on veth2, with its own router ID.
  adjacencyVRF = pkgs.writeText "adjacency-vrf.conf" (
    "frr defaults traditional\nlog syslog informational\n"
    + ospfInterface "veth0" "@secret_ospf.core@"
    + ospfInterface "veth2" "@secret_ospf.core@"
    + ospfRouters "" "192.0.2.1" announce
    + ospfRouters " vrf tenant" "192.0.2.3" announce
  );
  peerOSPF = pkgs.writeText "peer-ospf.conf" (
    "frr defaults traditional\nhostname peer\n"
    + ospfInterface "veth1" "example-key"
    + ospfInterface "veth3" "example-key"
    + ''
      interface lan
       ip ospf area 0.0.0.0
       ip ospf passive
       ipv6 ospf6 area 0.0.0.0
       ipv6 ospf6 passive
      exit
    ''
    + ospfRouters "" "192.0.2.2" ""
  );
  testdata = ../../../pkg/frr/testdata;
  edge = testdata + "/edge.conf";
  ospf = testdata + "/ospf.conf";
  vrrp = testdata + "/vrrp.conf";
  goldens = {
    router-none = testdata + "/none.conf";
    router-leaf = testdata + "/leaf.conf";
    router-edge = edge;
    router-vrf = testdata + "/vrf.conf";
    router-tracked = testdata + "/tracked.conf";
    router-source = testdata + "/source.conf";
    router-ospf = ospf;
    # Changes an area and a cost, removes the keys of the core links, announces the kernel's routes
    # without a policy and always announces the default route.
    router-ospf-changed = pkgs.runCommand "ospf-changed.conf" { } ''
      sed -e 's/ 0\.0\.0\.1$/ 0.0.0.2/' -e 's/cost 10$/cost 20/' \
        -e '/authentication/d' -e '/message-digest-key/d' -e 's/ route-map rp-statics$//' \
        -e 's/^ default-information originate$/ default-information originate always/' ${ospf} >$out
    '';
    router-vrrp = vrrp;
    # Changes a priority and an interval, removes the IPv6 address and lets the guests' virtual
    # router preempt.
    router-vrrp-changed = pkgs.runCommand "vrrp-changed.conf" { } ''
      sed -e 's/priority 200$/priority 150/' -e 's/advertisement-interval 500$/advertisement-interval 300/' \
        -e '/ipv6/d' -e '/no vrrp 2 preempt/d' ${vrrp} >$out
    '';
    # Changes a peer's password and removes a route-map entry.
    router-edge-changed = pkgs.runCommand "edge-changed.conf" { } ''
      sed -e 's/^\( neighbor peer-fabric password\) .*/\1 rotated/' \
        -e '/^route-map rp-nat64 deny 65535$/,/^exit$/d' ${edge} >$out
    '';
    # Renames the network's route-map. The reload changes the network in place.
    router-edge-renamed = pkgs.runCommand "edge-renamed.conf" { } ''
      sed 's/rp-nat64\b/rp-nat64-v2/' ${edge} >$out
    '';
    # Shows the transit peer another AS, and then a third. The reload changes it in place.
    router-edge-local-as = localAS 64511;
    router-edge-local-as-changed = localAS 64510;
    # A community-list with three entries, which FRR identifies by value. The variants remove the
    # first entry, so that the others move down one sequence number, and reorder the list.
    router-edge-list = communities [
      "65001:666"
      "65001:667"
      "65001:668"
    ];
    router-edge-list-shifted = communities [
      "65001:667"
      "65001:668"
    ];
    router-edge-list-reordered = communities [
      "65001:668"
      "65001:666"
      "65001:667"
    ];
  };
  # The edge golden with the AS number as in the transit peer's local-as.
  localAS =
    as:
    pkgs.runCommand "edge-local-as.conf" { } ''
      sed '/^ neighbor peer-transit remote-as 65001$/a\ neighbor peer-transit local-as ${toString as} no-prepend replace-as' ${edge} >$out
      grep -q 'local-as ${toString as}' $out
    '';
  # The edge golden with these communities in the community-list cl-blackhole.
  communities =
    values:
    pkgs.runCommand "edge-communities.conf" { } ''
      awk '/^bgp community-list standard cl-blackhole / {
        ${lib.concatImapStrings (
          i: v: ''print "bgp community-list standard cl-blackhole seq ${toString (5 * i)} permit ${v}"; ''
        ) values}
        next
      } { print }' ${edge} >$out
    '';
  # Pairs of configs: FRR starts with the first and reloads to the second. They cover peers, peer
  # groups, route-map entries, lists, address families, interfaces, BFD profiles and VRF instances
  # that are added and removed. They also cover a renamed route-map, moved and reordered
  # community-list entries, and a local-as that is added, changed and removed.
  transitions = [
    [
      "router-none"
      "router-edge"
    ]
    [
      "router-edge"
      "router-leaf"
    ]
    [
      "router-leaf"
      "router-edge"
    ]
    [
      "router-edge"
      "router-edge-changed"
    ]
    [
      "router-edge"
      "router-edge-renamed"
    ]
    [
      "router-edge"
      "router-edge-list"
    ]
    [
      "router-edge-list"
      "router-edge-list-shifted"
    ]
    [
      "router-edge-list"
      "router-edge-list-reordered"
    ]
    [
      "router-edge-list-shifted"
      "router-edge-list"
    ]
    [
      "router-edge"
      "router-edge-local-as"
    ]
    [
      "router-edge-local-as"
      "router-edge-local-as-changed"
    ]
    [
      "router-edge-local-as-changed"
      "router-edge"
    ]
    [
      "router-edge"
      "router-vrf"
    ]
    [
      "router-vrf"
      "router-tracked"
    ]
    [
      "router-tracked"
      "router-vrf"
    ]
    [
      "router-vrf"
      "router-source"
    ]
    [
      "router-source"
      "router-vrf"
    ]
    [
      "router-vrf"
      "router-none"
    ]
    [
      "router-none"
      "router-ospf"
    ]
    [
      "router-ospf"
      "router-ospf-changed"
    ]
    [
      "router-ospf-changed"
      "router-ospf"
    ]
    [
      "router-ospf"
      "router-edge"
    ]
    [
      "router-edge"
      "router-ospf"
    ]
    [
      "router-ospf"
      "router-none"
    ]
    [
      "router-none"
      "router-vrrp"
    ]
    [
      "router-vrrp"
      "router-vrrp-changed"
    ]
    [
      "router-vrrp-changed"
      "router-vrrp"
    ]
    [
      "router-vrrp"
      "router-ospf"
    ]
    [
      "router-ospf"
      "router-vrrp"
    ]
    [
      "router-vrrp"
      "router-none"
    ]
  ];
  # Prints FRR's running config with the full context on each line, sorted, because FRR orders some
  # commands by when they were given. The hostname is left out: a reload sets it, but a start keeps
  # the VM's.
  running = pkgs.writeShellScript "frr-running" ''
    vtysh -c 'show running-config' | ${lib.getExe pkgs.gawk} '
      /^(Building configuration|Current configuration:|frr version |hostname )/ || /^ *(!|exit|exit-address-family|exit-vrf|end)$/ || NF == 0 { next }
      {
        match($0, /^ */)
        depth = RLENGTH
        path[depth] = $0
        prefix = ""
        for (i = 0; i < depth; i++) if (i in path) prefix = prefix path[i] " >"
        # FRR keeps showing the bfd node and the node of a VRF even after their last line is gone.
        # The lines inside them already have the node as their context.
        if ($0 != "bfd" && $0 !~ /^vrf /) print prefix $0
      }' | sort
  '';
in
pkgs.testers.runNixOSTest {
  name = "chalkos-router-frr";
  nodes.machine =
    { lib, ... }:
    {
      imports = [ ../../../modules/frr ];
      # Declares the option that the FRR module's diagnostics set. chalkos's runtime does that in an
      # image.
      options.chalkos.diagnostics = lib.mkOption {
        type = lib.types.attrsOf lib.types.anything;
        default = { };
      };
      config = {
        # Images get this module argument from chalkos. The units use its sandbox.
        _module.args.chalkosLib = chalkosLib;
        chalkos.router.frr = {
          enable = true;
          inherit rendered;
          ospf = true;
          vrrp = true;
          shutdownMarker = "/run/frr-test/shutdown";
          vrrpHold = "/run/frr-test/vrrp-hold";
          vrrpTrack = "/run/frr-test/vrrp-track.json";
          fallback = goldens.router-none;
        };
        environment.systemPackages = [ pkgs.jq ];
        # NixOS's firewall drops OSPF (IP protocol 89). A router's own ruleset accepts it.
        networking.firewall.enable = false;
        # The test starts FRR itself for each config, with credentials that chalkd would provide.
        systemd.services = {
          frr = {
            wantedBy = lib.mkForce [ ];
            startLimitIntervalSec = 0;
            serviceConfig.LoadCredential = [ "secret:/run/chalkos/credentials/frr" ];
          };
        }
        // lib.genAttrs (map (d: "frr-${d}") daemons) (_: {
          startLimitIntervalSec = 0;
        });
      };
    };
  testScript = ''
    import difflib

    goldens = {${lib.concatStrings (lib.mapAttrsToList (n: f: ''"${n}": "${f}", '') goldens)}}

    def plan():
        return machine.succeed("${reload} -n /run/frr/frr.conf")

    # The daemons load their config after frr.service has started, and vtysh only shows the config
    # of running daemons. FRR therefore runs a config once each daemon's unit is active and a reload
    # has nothing to do. This also shows that reloading an unchanged config changes nothing.
    def start(name):
        machine.succeed(f"install -m 644 {goldens[name]} ${rendered} && systemctl restart frr")
        for unit in [${lib.concatMapStrings (d: ''"frr-${d}.service", '') daemons}]:
            machine.wait_for_unit(unit)
        machine.wait_until_succeeds("p=$(${reload} -n /run/frr/frr.conf) && test -z \"$p\"", timeout=60)

    def pid(daemon):
        return machine.succeed(f"systemctl show -P MainPID frr-{daemon}.service").strip()

    machine.wait_for_unit("multi-user.target")
    with subtest("the VM has no /bin/sh"):
        machine.succeed("rm -f /bin/sh && test ! -e /bin/sh")
        machine.succeed("mkdir -p /run/frr-test /run/chalkos/credentials/frr")
        machine.succeed("printf example-password >/run/chalkos/credentials/frr/bgp.fabric")
        machine.succeed("printf example-password >/run/chalkos/credentials/frr/bgp.password")
        machine.succeed("printf example-key >/run/chalkos/credentials/frr/ospf.core")

    # The route sources of router-source must be on links of the default VRF and of tenant,
    # otherwise fill leaves them out.
    machine.succeed(
        "ip link add srcd type dummy && ip address add 192.0.2.10/32 dev srcd && ip address add 2001:db8::10/128 dev srcd && ip link set srcd up",
        "ip link add tenant type vrf table 100 && ip link set tenant up",
        "ip link add srct type dummy && ip link set srct master tenant && ip address add 198.51.100.10/32 dev srct && ip link set srct up",
    )
    fresh = {}
    for name in goldens:
        with subtest(f"FRR runs {name}"):
            start(name)
            fresh[name] = machine.succeed("${running}")
    for line in ["ip protocol bgp route-map src-default-ipv4", "ipv6 protocol bgp route-map src-default-ipv6", "vrf tenant > ip protocol bgp route-map src-tenant-ipv4"]:
        if line not in fresh["router-source"].splitlines():
            raise Exception(f"FRR runs router-source without {line!r}:\n{fresh['router-source']}")

    for a, b in [${
      lib.concatMapStrings (t: ''("${lib.elemAt t 0}", "${lib.elemAt t 1}"), '') transitions
    }]:
        with subtest(f"{a} reloads to {b}"):
            start(a)
            cursor = machine.succeed("journalctl -n 1 -o export | sed -n 's/^__CURSOR=//p'").strip()
            machine.succeed(f"install -m 644 {goldens[b]} ${rendered} && systemctl reload frr")
            journal = f"journalctl -u frr.service -o cat --after-cursor='{cursor}'"
            machine.wait_until_succeeds(f"{journal} | grep -q 'chalkos-router-frr: FRR runs frr.conf'", timeout=30)
            out = machine.succeed(journal)
            print(out)
            if "vtysh refused commands" in out or "pass 2" in out:
                raise Exception(f"{a} reloaded to {b} in more than one clean pass")
            got = machine.succeed("${running}")
            if got != fresh[b]:
                diff = "".join(difflib.unified_diff(fresh[b].splitlines(True), got.splitlines(True), "fresh", "reloaded"))
                raise Exception(f"{a} reloaded to {b} differs from {b} loaded fresh:\n{diff}")
            if p := plan():
                raise Exception(f"after the reload to {b}, the reload plans:\n{p}")
    machine.succeed("ip link delete srct && ip link delete tenant && ip link delete srcd")

    # lan0 is a dummy link with the devices of the virtual router 1. They start held down, as the
    # image's udev rule would leave them. The router is alone on its link, so it becomes master for
    # both address families and lets the devices up. The hold of a reboot shuts the virtual router
    # down and holds the devices down. After the hold, the router becomes master again.
    with subtest("FRR runs a virtual router, which the hold shuts down"):
        machine.succeed(
            "ip link add lan0 type dummy && ip address add 192.0.2.2/24 dev lan0 && ip address add 2001:db8:1::2/64 dev lan0 && ip link set lan0 up",
            "ip link add vrrp4-1 link lan0 address 00:00:5e:00:01:01 type macvlan mode bridge && ip address add 192.0.2.1/24 dev vrrp4-1",
            "ip link add vrrp6-1 link lan0 address 00:00:5e:00:02:01 type macvlan mode bridge && ip link set vrrp6-1 addrgenmode random",
            "ip address add 2001:db8:1::1/64 dev vrrp6-1 nodad",
            "ip link set vrrp4-1 protodown on && ip link set vrrp6-1 protodown on",
            "ip link set vrrp4-1 up && ip link set vrrp6-1 up",
        )
        start("router-vrrp")
        states = "vtysh -c 'show vrrp json' | jq -r '.[] | select(.vrid == 1) | .v4.status + \" \" + .v6.status'"
        machine.wait_until_succeeds(f"test \"$({states})\" = 'Master Master'", timeout=30)
        for dev in ["vrrp4-1", "vrrp6-1"]:
            machine.wait_until_fails(f"ip -d link show {dev} | grep -q 'protodown on'", timeout=30)
        # Print what the status hook reads, for the recordings of its tests.
        print(machine.succeed("vtysh -c 'show vrrp json'"))
        machine.succeed("touch /run/frr-test/shutdown && systemctl reload frr")
        machine.succeed("vtysh -c 'show running-config' | grep -qx ' vrrp 1 shutdown'")
        if p := plan():
            raise Exception(f"while the hold lasts, the reload plans:\n{p}")
        machine.wait_until_succeeds(f"test \"$({states})\" = 'Initialize Initialize'", timeout=30)
        machine.succeed("ip -d link show vrrp4-1 | grep -q 'protodown on'")
        machine.succeed("rm /run/frr-test/shutdown && systemctl reload frr")
        machine.fail("vtysh -c 'show running-config' | grep -q 'vrrp 1 shutdown'")
        machine.wait_until_succeeds(f"test \"$({states})\" = 'Master Master'", timeout=30)
        # fill lowers a virtual router's priority while a link it tracks is down or a table lacks a
        # route it tracks. This works with a rendered priority and with vrrpd's default. vrrpd
        # advertises the new priority at once. A reload with the link up restores the old one.
        prio = "vtysh -c 'show vrrp json' | jq -r '.[] | select(.vrid == 1) | .v4.effectivePriority'"
        machine.succeed("ip link add wan0 type dummy && ip link set wan0 up")
        machine.succeed(
            "echo '[{\"vrid\": 1, \"table\": 254, \"links\": [\"wan0\"], \"routes\": [], \"priority\": 50},"
            " {\"vrid\": 2, \"table\": 254, \"links\": [], \"routes\": [\"203.0.113.0/24\"], \"priority\": 20}]'"
            " >/run/frr-test/vrrp-track.json"
        )
        machine.succeed("systemctl reload frr")
        machine.succeed("vtysh -c 'show running-config' | grep -qx ' vrrp 1 priority 200'")
        machine.succeed("vtysh -c 'show running-config' | grep -qx ' vrrp 2 priority 20'")
        machine.succeed("ip link set wan0 down && systemctl reload frr")
        machine.succeed("vtysh -c 'show running-config' | grep -qx ' vrrp 1 priority 50'")
        machine.wait_until_succeeds(f"test \"$({prio})\" = 50", timeout=30)
        machine.succeed("ip link set wan0 up && ip route add 203.0.113.0/24 dev wan0 && systemctl reload frr")
        machine.succeed("vtysh -c 'show running-config' | grep -qx ' vrrp 1 priority 200'")
        machine.fail("vtysh -c 'show running-config' | grep -q 'vrrp 2 priority'")
        machine.wait_until_succeeds(f"test \"$({prio})\" = 200", timeout=30)
        machine.succeed("rm /run/frr-test/vrrp-track.json && ip link delete wan0 && systemctl reload frr")
        # The VRRP hold, which survives a reboot, only shuts down the virtual router.
        machine.succeed("touch /run/frr-test/vrrp-hold && systemctl reload frr")
        machine.succeed("vtysh -c 'show running-config' | grep -qx ' vrrp 1 shutdown'")
        machine.fail("vtysh -c 'show running-config' | grep -q 'graceful-shutdown'")
        machine.succeed("rm /run/frr-test/vrrp-hold && systemctl reload frr")
        machine.fail("vtysh -c 'show running-config' | grep -q 'vrrp 1 shutdown'")
        machine.wait_until_succeeds(f"test \"$({states})\" = 'Master Master'", timeout=30)
        machine.succeed("ip link delete vrrp4-1 && ip link delete vrrp6-1 && ip link delete lan0")

    # The status hook asks these questions on every router. Without an instance, ospfd answers that
    # it has no neighbours, and ospf6d prints nothing.
    with subtest("FRR without OSPF instances answers the status's questions"):
        start("router-none")
        v4 = machine.succeed("vtysh -c 'show ip ospf vrf all neighbor json'").strip()
        v6 = machine.succeed("vtysh -c 'show ipv6 ospf6 vrf default neighbor json'").strip()
        if v4 != "{}" or v6 != "":
            raise Exception(f"without OSPF, ospfd answers {v4!r} and ospf6d {v6!r}")

    def session():
        try:
            machine.wait_until_succeeds(
                "vtysh -c 'show bgp neighbors 192.0.2.2 json' | jq -e '.\"192.0.2.2\".bgpState == \"Established\"'",
                timeout=60,
            )
        except Exception:
            print(machine.execute("vtysh -c 'show running-config'; vtysh -c 'show bgp neighbors'; ip netns exec peer vtysh --vty_socket /run/peer -c 'show bgp neighbors'; journalctl -u peer-bgpd.service")[1])
            raise
        machine.wait_until_succeeds("ip route show 198.51.100.0/24 proto bgp | grep -q .", timeout=30)
        machine.wait_until_succeeds("ip route show 203.0.113.0/24 | grep -q blackhole", timeout=30)

    with subtest("FRR runs a session with a password to a peer"):
        machine.succeed(
            "ip netns add peer",
            "ip link add veth0 type veth peer name veth1 netns peer",
            "ip address add 192.0.2.1/24 dev veth0 && ip link set veth0 up",
            "ip -n peer address add 192.0.2.2/24 dev veth1 && ip -n peer link set veth1 up && ip -n peer link set lo up",
            "install -d -o frr -g frr /run/peer /run/frr/peer",
            # With -N peer, the peer's daemons use their own mgmtd socket, where nothing listens.
            # Without it, the peer's zebra would register with the node's mgmtd as a second zebra,
            # and the two would take turns until mgmtd aborts.
            "systemd-run --unit=peer-zebra ip netns exec peer ${frr}/libexec/frr/zebra -N peer -f /dev/null"
            + " -i /run/peer/zebra.pid -z /run/peer/zserv.api --vty_socket /run/peer -A 127.0.0.1",
            "systemd-run --unit=peer-bgpd ip netns exec peer ${frr}/libexec/frr/bgpd -N peer -f ${peer}"
            + " -i /run/peer/bgpd.pid -z /run/peer/zserv.api --vty_socket /run/peer -A 127.0.0.1",
        )
        machine.succeed("install -m 644 ${crash} ${rendered} && systemctl restart frr")
        session()
        before = machine.succeed("${running}")

    with subtest("a killed bgpd starts again with its config"):
        old = pid("bgpd")
        machine.succeed(f"kill -9 {old}")
        machine.wait_until_succeeds(f"p=$(systemctl show -P MainPID frr-bgpd.service) && [ \"$p\" != 0 ] && [ \"$p\" != {old} ]", timeout=30)
        machine.wait_for_unit("frr-bgpd.service")
        session()
        if (got := machine.succeed("${running}")) != before:
            raise Exception(f"after bgpd's restart, FRR runs:\n{got}")

    with subtest("a killed zebra restarts its clients, which start again with their config"):
        old = {d: pid(d) for d in ["zebra", "bgpd", "staticd", "bfdd"]}
        mgmtd = pid("mgmtd")
        machine.succeed(f"kill -9 {old['zebra']}")
        for d, p in old.items():
            machine.wait_until_succeeds(f"n=$(systemctl show -P MainPID frr-{d}.service) && [ \"$n\" != 0 ] && [ \"$n\" != {p} ]", timeout=30)
            machine.wait_for_unit(f"frr-{d}.service")
        if pid("mgmtd") != mgmtd:
            raise Exception("zebra's failure restarted mgmtd")
        session()
        if (got := machine.succeed("${running}")) != before:
            raise Exception(f"after zebra's restart, FRR runs:\n{got}")

    # zebra does not install a route whose source is on no link. While the address is missing, the
    # frr effect's probe and a start wait for it. A reload leaves out the route-map's protocol line
    # and keeps the route, which uses veth0's address. With the address, a reload adds the
    # route-map, and zebra installs the routes again with that source. A reload without the
    # route-map undoes this.
    with subtest("BGP's routes take the source address of their route-map"):
        machine.succeed("ip link add src0 type dummy && ip link set src0 up")
        machine.succeed("install -m 644 ${unsourced} ${rendered} && systemctl restart frr")
        machine.wait_until_succeeds("ip route get 198.51.100.1 | grep -q 'src 192.0.2.1 '", timeout=60)
        machine.succeed("install -m 644 ${sourced} ${rendered}")
        if (status := machine.execute("${sourcesReady} ${dirOf rendered}")[0]) != 75:
            raise Exception(f"without the source address, the probe exits with {status}")
        machine.succeed("systemctl reload frr")
        machine.fail("vtysh -c 'show running-config' | grep -q 'protocol bgp route-map'")
        machine.succeed("ip route get 198.51.100.1 | grep -q 'src 192.0.2.1 '")
        machine.succeed("ip address add 192.0.2.100/32 dev src0")
        machine.succeed("${sourcesReady} ${dirOf rendered}")
        machine.succeed("systemctl reload frr")
        machine.wait_until_succeeds("ip route get 198.51.100.1 | grep -q 'src 192.0.2.100 '", timeout=30)
        if p := plan():
            raise Exception(f"after the reload to the route source, the reload plans:\n{p}")
        machine.succeed("ip address delete 192.0.2.100/32 dev src0")
        machine.succeed("systemctl restart --no-block frr && sleep 2 && ip address add 192.0.2.100/32 dev src0")
        machine.wait_until_succeeds("ip route get 198.51.100.1 | grep -q 'src 192.0.2.100 '", timeout=60)
        machine.wait_until_succeeds("test \"$(systemctl is-active frr)\" = active", timeout=30)
        machine.succeed("install -m 644 ${unsourced} ${rendered} && systemctl reload frr")
        machine.wait_until_succeeds("ip route get 198.51.100.1 | grep -q 'src 192.0.2.1 '", timeout=30)
        machine.succeed("ip link delete src0")
        # The kernel refuses a tentative IPv6 address as a route's source. veth0's address is
        # tentative until duplicate address detection ends.
        machine.succeed("mkdir -p /run/frr-test/v6 && printf 'route-map src-default-ipv6 permit 10\\n set src 2001:db8:1::100\\nexit\\nipv6 protocol bgp route-map src-default-ipv6\\n' >/run/frr-test/v6/frr.conf")
        if (status := machine.execute("ip -6 address add 2001:db8:1::100/64 dev veth0 && ${sourcesReady} /run/frr-test/v6")[0]) != 75:
            raise Exception(f"with a tentative source address, the probe exits with {status}")
        machine.wait_until_succeeds("${sourcesReady} /run/frr-test/v6", timeout=30)
        machine.succeed("ip -6 address delete 2001:db8:1::100/64 dev veth0 && rm -r /run/frr-test/v6")

    # The peer expects AS 65001 and refuses the router's own AS 65003. That AS must not appear in
    # any AS path between the two.
    with subtest("a peer shown another AS runs the session and sees that AS alone"):
        machine.succeed("install -m 644 ${shown} ${rendered} && systemctl restart frr")
        peer = "ip netns exec peer vtysh --vty_socket /run/peer"
        try:
            machine.wait_until_succeeds(f"{peer} -c 'show bgp ipv4 unicast 192.0.2.0/24 json' | jq -e '.paths[0].aspath.string == \"65001\"'", timeout=60)
            machine.wait_until_succeeds("vtysh -c 'show bgp ipv4 unicast 198.51.100.0/24 json' | jq -e '.paths[0].aspath.string == \"65002\"'", timeout=30)
        except Exception:
            print(machine.execute(f"vtysh -c 'show running-config'; vtysh -c 'show bgp neighbors'; vtysh -c 'show bgp ipv4 unicast'; {peer} -c 'show bgp ipv4 unicast'")[1])
            raise

    with subtest("FRR forms OSPF adjacencies with keys and learns the peer's routes"):
        machine.succeed(
            "ip -n peer link add lan type dummy && ip -n peer link set lan up",
            "ip -n peer address add 198.18.0.1/24 dev lan && ip -n peer address add 2001:db8:18::1/64 dev lan nodad",
            "systemd-run --unit=peer-ospfd ip netns exec peer ${frr}/libexec/frr/ospfd -N peer -f ${peerOSPF}"
            + " -i /run/peer/ospfd.pid -z /run/peer/zserv.api --vty_socket /run/peer -A 127.0.0.1",
            "systemd-run --unit=peer-ospf6d ip netns exec peer ${frr}/libexec/frr/ospf6d -N peer -f ${peerOSPF}"
            + " -i /run/peer/ospf6d.pid -z /run/peer/zserv.api --vty_socket /run/peer -A 127.0.0.1",
        )
        machine.succeed("install -m 644 ${adjacency} ${rendered} && systemctl restart frr")
        try:
            machine.wait_until_succeeds("ip route show 198.18.0.0/24 proto ospf | grep -q 'via 192.0.2.2 dev veth0'", timeout=90)
            machine.wait_until_succeeds("ip -6 route show 2001:db8:18::/64 proto ospf | grep -q 'via fe80::.* dev veth0'", timeout=90)
        except Exception:
            print(machine.execute("vtysh -c 'show running-config'; vtysh -c 'show ip ospf neighbor'; vtysh -c 'show ipv6 ospf6 neighbor'; ip netns exec peer vtysh --vty_socket /run/peer -c 'show ip ospf neighbor' -c 'show ipv6 ospf6 neighbor'; journalctl -u frr-ospfd.service -u frr-ospf6d.service -u peer-ospfd.service -u peer-ospf6d.service")[1])
            raise
        # Print what the routes hook reads, for the recordings of its tests.
        print(machine.succeed("vtysh -c 'show ip route ospf json'"))
        print(machine.succeed("vtysh -c 'show ipv6 route ospf6 json'"))

    # The node's kernel has a route for a prefix of each address family. OSPF announces these and
    # the default route.
    def announced():
        for family, prefix in [("", "198.19.0.0/24"), ("", "default"), ("-6", "2001:db8:19::/64"), ("-6", "default")]:
            machine.wait_until_succeeds(f"ip -n peer {family} route show {prefix} proto ospf | grep -q 'dev veth1'", timeout=60)

    with subtest("OSPF announces the kernel's routes and a default route"):
        machine.succeed(
            "ip link add stub type dummy && ip link set stub up",
            "ip address add 198.19.1.1/24 dev stub && ip -6 address add 2001:db8:19:1::1/64 dev stub nodad",
            "ip route add 198.19.0.0/24 via 198.19.1.254 dev stub && ip -6 route add 2001:db8:19::/64 via 2001:db8:19:1::fe dev stub",
        )
        announced()
        # Print what the status hook reads, for the recordings of its tests.
        print(machine.succeed("vtysh -c 'show ip ospf vrf all neighbor json'"))
        print(machine.succeed("vtysh -c 'show ipv6 ospf6 vrf all neighbor json'"))

    # During the hold, the node's router LSAs announce its links with the highest cost. The peer
    # keeps the routes through the node, because it has no other path.
    with subtest("the hold of a reboot puts the node's links at the highest cost"):
        running = "vtysh -c 'show running-config'"
        peer = "ip netns exec peer vtysh --vty_socket /run/peer"
        machine.succeed("touch /run/frr-test/shutdown && systemctl reload frr")
        machine.succeed(f"{running} | grep -qx ' max-metric router-lsa administrative'", f"{running} | grep -qx ' ipv6 ospf6 cost 65535'")
        if p := plan():
            raise Exception(f"while the hold lasts, the reload plans:\n{p}")
        machine.wait_until_succeeds(f"{peer} -c 'show ip ospf database router adv-router 192.0.2.1' | grep -q 'Metric: 65535'", timeout=30)
        machine.wait_until_succeeds(f"{peer} -c 'show ipv6 ospf6 database router adv-router 192.0.2.1 detail' | grep -q 65535", timeout=30)
        announced()
        machine.succeed("rm /run/frr-test/shutdown && systemctl reload frr")
        machine.fail(f"{running} | grep -q 'max-metric\\|cost 65535'")

    # The VRF tenant contains veth2, a second link to the peer. Its own instance forms adjacencies
    # there, while those of the default VRF stay up.
    with subtest("FRR forms OSPF adjacencies in a VRF"):
        machine.succeed(
            "ip link add tenant type vrf table 100 && ip link set tenant up",
            "ip link add veth2 type veth peer name veth3 netns peer && ip link set veth2 master tenant",
            "ip address add 100.64.0.1/24 dev veth2 && ip link set veth2 up",
            "ip -n peer address add 100.64.0.2/24 dev veth3 && ip -n peer link set veth3 up",
        )
        machine.succeed("install -m 644 ${adjacencyVRF} ${rendered} && systemctl reload frr")
        try:
            machine.wait_until_succeeds("ip route show vrf tenant 198.18.0.0/24 proto ospf | grep -q 'via 100.64.0.2 dev veth2'", timeout=90)
            machine.wait_until_succeeds("ip -6 route show vrf tenant 2001:db8:18::/64 proto ospf | grep -q 'dev veth2'", timeout=90)
            machine.wait_until_succeeds("ip route show 198.18.0.0/24 proto ospf | grep -q 'via 192.0.2.2 dev veth0'", timeout=30)
        except Exception:
            print(machine.execute("vtysh -c 'show running-config'; vtysh -c 'show ip ospf vrf all neighbor'; vtysh -c 'show ipv6 ospf6 vrf all neighbor'; ip netns exec peer vtysh --vty_socket /run/peer -c 'show ip ospf neighbor' -c 'show ipv6 ospf6 neighbor'; journalctl -u frr-ospfd.service -u frr-ospf6d.service -u peer-ospf6d.service")[1])
            raise
        if p := plan():
            raise Exception(f"in the VRF, the reload plans:\n{p}")
        print(machine.succeed("vtysh -c 'show ip ospf vrf all neighbor json'"))
        print(machine.succeed("vtysh -c 'show ipv6 ospf6 vrf all neighbor json'"))
  '';
}
