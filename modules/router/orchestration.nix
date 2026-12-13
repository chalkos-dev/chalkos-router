# How chalkctl upgrade or the chalkos controller changes the routers of a cluster: one at a time,
# each held around its reboot so that another router carries the routes and the virtual addresses.
# Before a router reboots, another one confirms that its own sessions are up and its virtual
# routers run, and the facts show another router as backup of each virtual router the router is
# master of, a gate that is disruptive with fewer than two routers. The router then announces a
# graceful shutdown of its sessions, so its peers move to other paths while the sessions stay up,
# and shuts its virtual routers down, so another router takes their addresses. Once it boots, it is
# ready when its sessions are up again; the shutdown it announced, which the reboot cleared, and the
# virtual routers' hold, which the reboot kept, are ended in any case, also after a run stopped
# before the reboot. The cluster is healthy while every
# router's sessions that were established since its bgpd created them are up: a session a delivery
# just added, whose peer router gets its config later in the same run, degrades nothing until it
# first comes up. A router's boot is healthy whatever its sessions: one whose sessions stay down for
# the ready phase's 5m keeps its new image and stays held, and the run pauses at its ready gate,
# with the routing hook's answer, until the sessions come up and the cluster's health settles; a
# pause longer than --max-pause stops the run there, for --resume.
{
  chalkosLib,
  config,
  lib,
  ...
}:
let
  inherit (chalkosLib) cel on;
  hooks = config.chalkos.hooks;
in
{
  config = lib.mkIf config.chalkos.router.bgp.enable {
    chalkos.orchestration = {
      # node.status.router: {bgp, shutdown, peers: [{node, vrf, name, neighbor, state,
      # established, shutdown, everEstablished}], vrrp: [{interface, vrid, family, state}]}.
      facts = hooks.facts;
      roles.member = cel "true";
      order = [
        {
          select = cel "role.member";
          maxParallel = 1;
        }
      ];
      # A router's sessions are no part of its boot's health: a peer that stays down, as a dead
      # upstream, pauses the run at the ready gate and never rolls the router back.
      health = {
        # Every router's sessions, joined into one list. A session never established since bgpd
        # created it is left out: the routers of a run get their config one at a time, so a
        # session between two of them is down from the first one's delivery to the second's, and
        # the run would pause between them for good. A new session that stays down shows in the
        # router's status, and the ready gate waits for every session after a reboot. A session the
        # config shuts down is down on purpose and left out too.
        cluster = [ (hooks.facts.on (on.each (cel "role.member")) { }) ];
        expect = cel "facts.peers.all(p, p.established || p.shutdown || !p.everEstablished)";
        settle = "30s";
      };
      phases = {
        beforeReboot = {
          gates = [
            (hooks.peer-carries.on (on.anyOf (cel "role.member && node.name != target.name")) {
              args.away = cel "target.name";
              # The virtual routers the target is master of, and those each other router runs as
              # backup, by the routers' facts, as "<vrid> (<family>)": a router's virtual router IDs
              # are its own, whatever the link.
              args.masters = cel ''
                has(target.status.router) ? target.status.router.vrrp.filter(v, v.state == "Master")
                  .map(v, string(v.vrid) + " (" + v.family + ")") : []
              '';
              args.backups = cel ''
                cluster.nodes.filter(n, n.name != target.name && n.role.member && has(n.status.router))
                  .map(n, n.status.router.vrrp.filter(v, v.state == "Backup").map(v, string(v.vrid) + " (" + v.family + ")"))
              '';
              disruptive = {
                when = cel "cluster.nodes.filter(n, n.role.member).size() < 2";
                reason = cel ''"no other router carries the routes and virtual addresses while " + target.name + " reboots"'';
              };
            })
          ];
          actions = [ (hooks.bgp-shutdown.on on.target { }) ];
          timeout = "5m";
          onTimeout = "pause";
          # The other routers' sessions with the router are down from its shutdown until its
          # sessions are up again.
          expectDegraded = {
            when = cel "true";
            for = "15m";
          };
        };
        # Sessions that stay down past the timeout, as with a dead upstream, pause the run at the
        # ready gate, holding the router on its new image, rather than failing it.
        ready = {
          gates = [ (hooks.routing.on on.target { }) ];
          timeout = "5m";
          onTimeout = "pause";
        };
        afterReboot.actions = [ (hooks.bgp-restore.on on.target { completion = true; }) ];
      };
    };
    # The holds in virtual time: the scenarios of sim/scenarios against the model of sim/model.yaml.
    chalkos.tests.router-holds = chalkosLib.simulation {
      scenarios = ../../sim/scenarios;
      model = ../../sim/model.yaml;
    };
  };
}
