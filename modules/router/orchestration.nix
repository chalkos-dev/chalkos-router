# The comments # --8<-- mark the section the docs include.

# How chalkctl upgrade and the chalkos controller update the routers of a cluster. Routers are
# updated one at a time, and each is held around its reboot, so that another router carries its
# routes and virtual addresses.
#
# 1. Before the reboot, a gate waits until another router has its sessions up and its virtual routers
#    running, and until each virtual router that the target is master of has a backup. With more than
#    two routers, a second gate waits for each router that backs up one of them, since any of these
#    may take it over. With fewer than two routers, the first gate asks to accept the disruption.
# 2. The router announces a graceful shutdown, so its peers move to other paths while the sessions
#    stay up. It also shuts down its virtual routers, so another router takes over their addresses.
# 3. After the reboot, the router is ready when its sessions are up again.
# 4. bgp-restore ends the graceful shutdown and the hold of the virtual routers. The reboot clears the
#    shutdown but keeps the hold. bgp-restore also runs if the run stopped before the reboot.
#
# Sessions that stay down never roll a router back. If they are still down after the ready phase's 5
# minutes, the router keeps its new image and its hold, and the run pauses at the ready gate. It
# continues when the sessions are up and the cluster's health has settled. After --max-pause the run
# stops and can be continued with --resume.
#
# The cluster is healthy while all sessions are up that have been established since bgpd created
# them. A session that a delivery has just added does not count until it first comes up, because its
# peer router may get its config later in the same run.

{
  chalkosLib,
  config,
  lib,
  ...
}:
let
  inherit (chalkosLib) cel on;
  hooks = config.chalkos.hooks;
  # Whether the facts of all routers have masterOf and backupOf, which routers of older images lack.
  # Until then, the gates compare virtual routers by ID and family alone, and take a gateway of
  # another link that has the same ID for the same one.
  haveGateways = "cluster.nodes.all(n, !has(n.status.router) || has(n.status.router.backupOf))";
  # The arguments of peer-carries. masters lists the gateways that the target is master of. backups
  # lists, for each other router, those it runs as backup. Both come from the routers' facts, as
  # "<vrid> (<family>) <address>", or without the address while a router's facts lack it.
  peerCarriesArgs = {
    away = cel "target.name";
    masters = cel ''
      !has(target.status.router) ? [] : ${haveGateways} ? target.status.router.masterOf :
        target.status.router.vrrp.filter(v, v.state == "Master").map(v, string(v.vrid) + " (" + v.family + ")")
    '';
    backups = cel ''
      ${haveGateways} ?
        cluster.nodes.filter(n, n.name != target.name && n.role.member && has(n.status.router))
          .map(n, n.status.router.backupOf) :
        cluster.nodes.filter(n, n.name != target.name && n.role.member && has(n.status.router))
          .map(n, n.status.router.vrrp.filter(v, v.state == "Backup").map(v, string(v.vrid) + " (" + v.family + ")"))
    '';
  };
in
{
  config = lib.mkIf config.chalkos.router.bgp.enable {
    chalkos.orchestration = {
      # The facts are node.status.router:
      #   {bgp, shutdown, peers: [{node, vrf, name, neighbor, state, established, shutdown,
      #   everEstablished}], vrrp: [{interface, vrid, family, state}], masterOf, backupOf}
      facts = hooks.facts;
      roles.member = cel "true";
      order = [
        {
          select = cel "role.member";
          maxParallel = 1;
        }
      ];
      # --8<-- [start:health]
      # There is no boot health check for sessions. A peer that stays down, such as a dead upstream,
      # must pause the run at the ready gate and not roll the router back.
      health = {
        # All routers' sessions in one list.
        #
        # Sessions that have never been established since bgpd created them do not count. Routers
        # get their config one at a time, so a new session between two of them is down until both
        # have it, and the run would pause forever. A new session that stays down still shows in the
        # router's status, and the ready gate waits for every session after a reboot.
        #
        # Sessions that the config shuts down do not count either.
        cluster = [ (hooks.facts.on (on.each (cel "role.member")) { }) ];
        expect = cel "facts.peers.all(p, p.established || p.shutdown || !p.everEstablished)";
        settle = "30s";
      };
      # --8<-- [end:health]
      phases = {
        beforeReboot = {
          gates = [
            # --8<-- [start:gate]
            (hooks.peer-carries.on (on.anyOf (cel "role.member && node.name != target.name")) {
              args = peerCarriesArgs;
              disruptive = {
                when = cel "cluster.nodes.filter(n, n.role.member).size() < 2";
                reason = cel ''"no other router carries the routes and virtual addresses while " + target.name + " reboots"'';
              };
            })
            # --8<-- [end:gate]
            # The first gate asks one router, which may not run the target's virtual routers. In a
            # pair, it is the one that takes them over.
            (hooks.peer-carries.on
              (on.each (cel ''
                role.member && node.name != target.name && has(node.status.router) && has(target.status.router) &&
                (${haveGateways} ? node.status.router.backupOf.exists(b, b in target.status.router.masterOf) :
                  node.status.router.vrrp.exists(b, b.state == "Backup" &&
                    target.status.router.vrrp.exists(m, m.state == "Master" && m.vrid == b.vrid && m.family == b.family)))
              ''))
              {
                when = cel "cluster.nodes.filter(n, n.role.member).size() > 2";
                args = peerCarriesArgs;
              }
            )
          ];
          actions = [ (hooks.bgp-shutdown.on on.target { }) ];
          timeout = "5m";
          onTimeout = "pause";
          # The other routers' sessions with this router are down from its shutdown until its
          # sessions are up again.
          expectDegraded = {
            when = cel "true";
            for = "15m";
          };
        };
        # --8<-- [start:ready]
        # If sessions stay down past the timeout, for example because of a dead upstream, the run
        # pauses here and does not fail. The router keeps its new image and stays held.
        ready = {
          gates = [ (hooks.routing.on on.target { }) ];
          timeout = "5m";
          onTimeout = "pause";
        };
        afterReboot.actions = [ (hooks.bgp-restore.on on.target { completion = true; }) ];
        # --8<-- [end:ready]
      };
    };
    # Simulates the holds in virtual time with the scenarios of sim/scenarios and the model
    # sim/model.yaml.
    chalkos.tests.router-holds = chalkosLib.simulation {
      scenarios = ../../sim/scenarios;
      model = ../../sim/model.yaml;
    };
  };
}
