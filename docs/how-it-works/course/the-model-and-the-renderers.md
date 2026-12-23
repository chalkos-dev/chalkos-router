---
title: "The model and the renderers"
description: "Chapter 2 of the course: how a router's documents become files, and how a renderer refuses a delivery"
---

# The model and the renderers

Chapter 2 of [the course](../index.md#the-course). It takes about 40 minutes: 15 for
this page and 25 for its readings. The homework is optional.

## The problem

A router's documents say one thing in several places. A `VRF` document lists its links, and the
`Network` documents decide which unit networkd applies to each link. A `BGPPeer` names interfaces,
and the VRF of each follows from both of those kinds. Every one of these documents can fit its
schema while the set contradicts itself.

The programs that read the rendered files do not report such a contradiction. networkd applies to
a link the first unit that matches it, and a `VRF=` in a unit that matches no link changes
nothing. The delivery would succeed, and the router would route otherwise than its documents say.

[A delivery from end to end](https://chalkos.dev/how-it-works/course/a-delivery-from-end-to-end/),
a chapter of the chalkos course, follows a delivery through chalkd: the schemas, the rules, the
validators, the renderers and their checks, the config slot, the effects. A renderer is a program
of the flavor, and it may refuse. The router checks there what documents mean together.

## The picture

- Each output has one renderer, `chalkos-router render <output>`. An output's `inputs` name the
  kinds it reads, and chalkd gives the renderer the documents of those kinds alone: as JSON on
  standard input, with the schemas' defaults and without the `Secret` documents. The renderer
  writes its files to the directory `$OUT`.
- Every renderer first builds the model of `pkg/derive` from its input. The model decodes the
  documents and resolves what spans them: the links that the `Network` documents name, the VRF of
  each link, the sessions of each peer.
- The model checks while it resolves. The answer that a renderer writes to a file is the answer
  that was checked, so the two cannot differ.
- A renderer that finds a contradiction writes no file. It prints a refusal report on standard
  output, and chalkd refuses the delivery before it stores anything.
- After a renderer wrote its files, the output's check runs the program that will read them.

<figure class="course-figure" id="fig-derive-delivery">
--8<-- "docs/how-it-works/course/figures/derive-delivery.svg"
<figcaption>The way of a router's documents through chalkd. The figure draws three of the outputs. A router image has more, and each has a renderer.</figcaption>
</figure>

The steps follow two deliveries to the router r1. The first is the config of the test
`vrf-unmatched`, whose VRF names a link that no `Network` matches. The second corrects it. Before
step 4, decide which of the three renderers refuses.

<div class="course-steps" data-figure="fig-derive-delivery" markdown>

1. r1 runs a config with a `Router` document and the `Network` document `10-mgmt`, which matches
   `eth0`. The operator adds the `VRF` document `tenant` with table 100 and the interface `eth9`,
   and runs `chalkctl config apply`. chalkctl checks the documents against the schemas and the
   rules it can evaluate, and finds nothing.
   { data-lit="chalkctl documents" data-text="docs-1='Router, Network 10-mgmt for eth0,' docs-2='new: VRF tenant with eth9'" }
2. chalkd checks the whole set again. The schema of `VRF` takes the table and the interface's
   name. No other VRF has table 100 or names `eth9`, so the uniqueness check passes. The rules of
   the kind take the VRF's name and its table. The flavor declares no validator.
   { data-lit="f-send schemas rules validators f-checks" data-set="schemas=active rules=active validators=inactive" }
3. chalkd starts the renderers, one program for each output. Each gets the documents of its
   output's `inputs`. The outputs `networkd`, `router-nftables` and `frr` all name `VRF` and
   `Network`.
   { data-lit="f-in r-networkd r-nftables r-frr" }
4. Each renderer calls `derive.Build`. The model lists the links that the `Network` documents
   name, which is `eth0` alone, and finds the VRF of each as networkd would. The VRF's `eth9` has
   no `Network`, so networkd would never put `VRF=tenant` on a link. `Build` returns a refusal
   that names the document `VRF/tenant` and the field `spec.interfaces[0]`.
   { data-lit="model" data-set="model=bad" data-text="model-links='eth0, from 10-mgmt' model-vrfs='eth0: default' model-fault='eth9 of VRF tenant: no Network'" }
5. All three renderers refuse, because all three built the same model. Each prints the refusal
   report on standard output and exits with 1. None wrote a file. The output `router-sysctl`
   renders, because its inputs name neither kind.
   { data-lit="r-networkd r-nftables r-frr f-refuse report" data-set="r-networkd=bad r-nftables=bad r-frr=bad report=bad" data-text="networkd-note='exits 1, writes no file' nftables-note='exits 1, writes no file' frr-note='exits 1, writes no file' report-note='the same from each of them'" }
6. chalkd runs every renderer and collects the reports. It shows a refusal that several programs
   print once, stores nothing and answers the call with an error. The outputs that the services
   read stay as they are. chalkctl prints
   `chalkctl: r1: the config is refused: VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth9, …`.
   { data-lit="report f-answer answer staging" data-set="answer=bad staging=empty" data-text="answer-1='chalkctl: r1: the config is refused:' answer-2='VRF/tenant: spec.interfaces[0]: …' staging-note='left unused, nothing is stored'" }
7. The operator adds the `Network` document `20-tenant`, which matches `eth9`, and applies again.
   The schemas and the rules pass as before. The renderers start, and each builds the model: it
   has two links now, and `20-tenant` is the first `Network` to match `eth9`, so the link is in
   the VRF.
   { data-lit="documents f-send f-in model r-networkd r-nftables r-frr report answer" data-set="model=active r-networkd=active r-nftables=active r-frr=active report=inactive answer=empty" data-text="docs-2='new: Network 20-tenant for eth9' model-links='eth0, eth9' model-vrfs='eth9: tenant, by 20-tenant' model-fault='no contradiction' networkd-note='reads Network, VRF, WireGuard, …' nftables-note='reads Router, VRF, Network, …' frr-note='reads BGP, VRF, Network, …' report-note='no renderer prints one' answer-1='the first delivery was refused,' answer-2='the second is under way'" }
8. Each renderer writes its files to its directory in the staging directory. The renderer of
   `networkd` writes the VRF's device as `00-vrf-tenant.netdev` and `00-vrf-tenant.network`, and
   adds `VRF=tenant` to `20-tenant.network`. The other two write `ruleset.nft` and `frr.conf`.
   { data-lit="f-model r-networkd r-nftables r-frr f-stage staging" data-set="r-networkd=written r-nftables=written r-frr=written staging=staged" data-text="networkd-note='00-vrf-tenant.netdev, VRF=tenant' nftables-note='writes ruleset.nft' frr-note='writes frr.conf' staging-note='networkd, router-nftables, frr, …'" }
9. The checks run on the staged files. `nft --check` has the kernel read the ruleset, in a user
   and network namespace of its own. `vtysh --dryrun` parses `frr.conf` with the commands of
   FRR's daemons. Both exit with 0. The output `networkd` has no check.
   { data-lit="f-check c-nft c-frr" data-set="c-nft=active c-frr=active" data-text="nft-note='exit 0: the kernel takes it' vtysh-note='exit 0: every line parses'" }
10. chalkd writes the config to its slot and swaps the outputs in. Only the files of `networkd`
    differ from those of the running config, so only the effects that name this output are due.
    `vrf` reloads `router-vrf.service`, and then `networkd` reloads `systemd-networkd.service`,
    which creates the device `tenant` and moves `eth9` into it. The effects of DHCP and of the
    resolvers name the output too. No effect reloads the firewall or FRR.
    { data-lit="staging f-effects effects answer" data-set="staging=active effects=active answer=active" data-text="staging-note='swapped in as the outputs' effects-note='vrf, then networkd' answer-1='no refusal:' answer-2='the delivery is stored and applied'" }

</div>

Without the model the first delivery would have passed, and the fault would have shown later, as
traffic in the wrong table.

### A feature adds its kinds to the outputs that need them

An output is declared in Nix, and other modules add to its `inputs`. The VRF module replaces the
base's renderer of `networkd` with the router's own, and it gives the VRFs to the firewall and to
FRR:

```nix title="modules/router/vrf/default.nix"
--8<-- "modules/router/vrf/default.nix:inputs"
```

The inputs decide which renderers can refuse a document. They also bound what a change touches:
a renderer whose input did not change writes the same files, and an effect is due only when the
files of its outputs change.

### A schema, a rule and the model check different things

Three layers refuse a document before any renderer starts, and each sees less than the next.
The examples are refusals of the flavor's tests:

| Layer | What it sees | A refusal |
| --- | --- | --- |
| Schema | One field of one document: its type, its pattern, its range | `Shaper "wan": - at '/spec/upload': '40Mbit' does not match pattern '^(?:[1-9][0-9]{0,6}[KMG])$'` |
| Reference and uniqueness checks, which a schema declares | One field across the documents: a name that must exist, a value that only one document may hold | `Shaper/wan, Shaper/wan2: spec.interface "wan0" is not unique; give each link one Shaper` |
| Rule | A CEL expression over one document, which may look up other documents by kind and name | `Shaper uplinkuplink has a name of more than 11 characters, which its device ifb-<name> does not take as an interface's name; give it a shorter one` |
| Model | What the documents mean together to the program that reads the files | `VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth9, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so give it one` |

The first three need no node. chalkctl runs the schemas and the rules before it sends a config,
and `chalkctl validate` runs them without sending anything. They are also bounded: a rule is one
expression with a cost limit, and a uniqueness check compares the values of one field.

The model is Go code, and it runs only where the renderers run: on the node, at a delivery or at
`chalkctl config apply --dry-run`, and in the image's tests. It reads the documents as the
program does that gets the files. To find a link's VRF it sorts the `Network` documents by unit
name, matches each `Name=` as systemd does and takes the first match. This test of the model
shows the result:

```go title="pkg/derive/vrf_test.go"
--8<-- "pkg/derive/vrf_test.go:links"
```

The VRF names a glob and no `Network`. The model puts `10-swp` and `20-swp` into `tenant`,
because every link that they may match is one of the VRF's. A rule could compare the names, but
it could not tell which unit networkd picks.

The model checks in steps. It checks the VRFs' links first, and what reads the links, such as
the peers' sessions, once those pass. Within a step it reports every fault it finds.

### A refusal names a document and a field

A refusal is a value with four fields: the document's `kind` and `name`, the `path` of the field,
and a `message`. The model makes one with `refusals.Errorf`, a function of chalkos. The program's
`main` turns the refusals in an error into the report:

```go title="cmd/chalkos-router/main.go"
--8<-- "cmd/chalkos-router/main.go:report"
```

The report is one JSON object on standard output:

```json
{"refusals":[{"kind":"VRF","name":"tenant","path":"spec.interfaces[0]","message":"VRF tenant names the interface eth9, …"}]}
```

chalkd prints each refusal as `<Kind>/<name>: <path>: <message>` after `the config is refused:`
and joins several with `; `. The renderer also writes every error to standard error, which
reaches only the node's journal, because an error may quote a document.

The model returns a second sort of error. A value that could add a line to a rendered file, such
as a line break in a name, cannot pass the schemas. Should a document bypass them, the model
fails with `internal error: …`, which is no refusal. The renderer prints no report, and chalkd
answers `output frr: its renderer failed (exit 1)` with the unit whose journal holds the message.

### A check runs the program that reads the file

The model knows the documents, not the grammar of every file. So an output can declare a `check`,
a command that chalkd runs on the staged files in the sandbox:

```nix title="modules/router/firewall/default.nix"
--8<-- "modules/router/firewall/default.nix:output"
```

| Output | Check |
| --- | --- |
| `router-nftables` | `nft --check`, in a user and network namespace of its own |
| `frr` | `vtysh --dryrun`, which parses the file with the daemons' commands |
| `unbound` | `unbound-checkconf` on each resolver's config |
| `jool` | `jool file check` on each instance's file |
| `kea` | `kea-dhcp4 -t` and `kea-dhcp6 -t` |
| `dhcp-relay` | `dnsmasq --test` on each relay's config |
| `chrony-server` | `chronyd -p` |
| `networkd` and the other outputs | none |

A check answers with its exit status alone, so a failed check names no document. The message is
`output router-nftables: its check refused the rendered files (exit 1)`, followed by the unit
whose journal has the program's words. A check that fails is therefore a bug of the renderer or a
gap of the model, which should have refused the documents with a message that an operator can
act on.

### The tests pin the messages

Operators act on a refusal's message, so tests hold its wording. An image test delivers a config
to chalkd as the node r1, in the Nix sandbox and with the image's own programs, and names the
refusals it expects:

```nix title="modules/router/vrf/default.nix"
--8<-- "modules/router/vrf/default.nix:unmatched"
```

Its config is the first delivery of the steps above:

```yaml title="modules/router/vrf/tests/unmatched.yaml"
--8<-- "modules/router/vrf/tests/unmatched.yaml"
```

Most refusals are cases of a feature's `tests/refusals.json`: base documents and, for each case,
the documents it adds and the refusals it expects. `modules/router/refusal-tests.nix` makes one
image test of each case, because two faults in one config hide each other. The schemas stop at
the first refused document, and the rules do not run after a failed uniqueness check.

The examples' tests cover the other outcome. They deliver each config of `examples/` and compare
every output with the golden files in `modules/router/tests`. The Go tests of `pkg/derive` hold
the model's messages without an image.

## Read

Read these sections in this order. They take about 25 minutes. Each one comes with something to
look for.

1. [Membership follows how networkd picks a Network](../vrfs.md#membership-follows-how-networkd-picks-a-network),
   6 minutes. Look for the case in which the model cannot tell whether a `Network` matches a
   link, and for what it does then.
2. [A peer's interfaces expand against the Network documents](../bgp.md#a-peers-interfaces-expand-against-the-network-documents),
   2 minutes. Look for the link that gets no session although a document names it.
3. [The check parses the config, and the renderer checks the rest](../bgp.md#the-check-parses-the-config-and-the-renderer-checks-the-rest),
   6 minutes. Look for what `vtysh --dryrun` does not catch, and for the layer that catches it.
4. [Fix a refused delivery](../../configure/vrfs.md#fix-a-refused-delivery), 5 minutes. For each
   message of the first table, name the two documents that contradict each other.
5. [Refusal report](https://chalkos.dev/reference/extension-runtime/#refusal-report) and
   [Check environment](https://chalkos.dev/reference/extension-runtime/#check-environment), on
   the site of chalkos, 6 minutes. Look for the limits of a report, and for what a check may open
   that a renderer may not.

## In the code

| Mechanism | Code |
| --- | --- |
| The program: its renderers by output, and the report | `cmd/chalkos-router/main.go` |
| The input, the model and `Build` | `pkg/derive/derive.go` |
| The links' VRFs as networkd picks them, and `Name=` as systemd reads it | `pkg/derive/vrf.go`, `pkg/derive/match.go`, `pkg/derive/network.go` |
| A feature's view of the model and its checks | `pkg/derive/bgp.go`, `pkg/derive/wireguard.go` and their neighbours |
| One renderer for each output | `pkg/render` |
| An output's inputs, renderer and check | `modules/router/firewall/default.nix`, `modules/router/vrf/default.nix`, `modules/frr/default.nix` |
| The image tests of refusals | `modules/router/refusal-tests.nix`, `tests/refusals.json` in a feature's directory |
| The golden files of the examples' outputs | `modules/router/tests` |
| Refusals, internal errors and the report's format, in chalkos | `pkg/outputs/render`, `pkg/refusals` |

## Check yourself

Answer each question before you open it.

??? question "`chalkctl validate` accepts a config, and `chalkctl config apply` then refuses it with a message about a VRF's interface. Which layer refused, and how can the operator ask it without changing the node?"

    The model did. `chalkctl validate` runs the schemas, the rules and the uniqueness checks on
    the workstation, and no renderer. The model runs in the renderers, which need the node's
    image. `chalkctl config apply --dry-run` sends the config to chalkd, which renders and checks
    it and stores nothing.

??? question "Ten outputs of an image name `VRF` and `Network` in their inputs. A delivery has the fault of the steps above. How many refusals does the operator read?"

    One. Every one of the ten renderers builds the model, gets the same refusal and prints it in
    its report. chalkd collects the reports of all renderers and shows a refusal that several
    programs print once.

??? question "A new feature reads the `VRF` documents in its renderer, but its module does not add `VRF` to its output's `inputs`. What does the renderer see, and what does the operator see?"

    The renderer gets no `VRF` document, because chalkd passes only the kinds of the inputs. Its
    model holds none, so the renderer writes its file as if the config had no VRF, and refuses
    nothing. The delivery succeeds with a file that ignores the VRFs.

??? question "A delivery fails with `output router-nftables: its check refused the rendered files (exit 1)`. Where does a contributor look, and what is the fix likely to be?"

    In the journal of the unit that the message names, which has what `nft` wrote. The documents
    passed the schemas, the rules and the model, and the renderer wrote a ruleset that the kernel
    does not take. Either the renderer writes wrong syntax, or the model lets a combination of
    documents through that it should refuse with a message about a document.

??? question "A renderer exits with 1 and prints a refusal report. Another exits with 1 and prints nothing on standard output. What does chalkd answer in each case?"

    The first is a refusal: `the config is refused:` and each refusal with its document and
    field. The second is a failure of the renderer: `output <name>: its renderer failed (exit 1)`
    and the unit whose journal has the error. An internal error of the model is of the second
    sort, because it tells of a bug in a schema or a rule and not of a fault in the config.

## Homework

Each exercise stands alone. They need a checkout of chalkos-router and Nix, and no virtual
machine. Run the commands from the root of the checkout, in the shell that `nix develop` opens.

### Observe: a renderer refuses

About 10 minutes. Write the input that chalkd would give a renderer for the first delivery of the
steps. It leaves out the `Router` document, because only chalkd adds a schema's defaults:

```sh
mkdir -p /tmp/course/out
cat > /tmp/course/unmatched.json <<'EOF'
{"node": {"name": "r1"}, "documents": {
  "Network": [
    {"apiVersion": "networkd.chalkos.dev/v1alpha1", "kind": "Network",
     "metadata": {"name": "10-mgmt"}, "spec": {"match": {"name": "eth0"}}}
  ],
  "VRF": [
    {"apiVersion": "router.chalkos.dev/v1alpha1", "kind": "VRF",
     "metadata": {"name": "tenant"}, "spec": {"table": 100, "interfaces": ["eth9"]}}
  ]
}}
EOF
```

Predict what the renderer of `frr` prints on standard output and on standard error, its exit
status, and the files in `$OUT`. Then run it:

```sh
OUT=/tmp/course/out go run ./cmd/chalkos-router render frr < /tmp/course/unmatched.json
ls /tmp/course/out
```

??? success "The refusal"

    ```text
    {"refusals":[{"kind":"VRF","name":"tenant","path":"spec.interfaces[0]","message":"VRF tenant names the interface eth9, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so give it one"}]}
    chalkos-router: VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth9, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so give it one
    exit status 1
    ```

    The first line is the report on standard output, the second the error on standard error, and
    `go run` adds the third. The directory is empty. `render router-sysctl` prints the same report
    for this input, because `Build` checks whatever it is given. On a node it never does: the
    output's inputs name neither `VRF` nor `Network`.

Now correct the input. Add a second `Network` after `10-mgmt`, named `20-tenant`, that matches
`eth9`, and save the result as `/tmp/course/matched.json`. Predict the files that the renderer
of `networkd` writes, and which of them names the VRF. Its argument is the directory of
networkd's schemas, of which the repository keeps a copy for its tests:

```sh
OUT=/tmp/course/out go run ./cmd/chalkos-router render networkd \
  pkg/render/testdata/networkd-schemas < /tmp/course/matched.json
ls /tmp/course/out
cat /tmp/course/out/20-tenant.network
```

??? success "The units"

    ```text
    00-vrf-tenant.netdev
    00-vrf-tenant.network
    10-mgmt.network
    20-tenant.network
    [Match]
    Name=eth9

    [Network]
    VRF=tenant
    ```

    The renderer prints nothing and exits with 0. The `VRF` document became a device, and its
    interface became `VRF=` in the unit that networkd applies to `eth9`. The document `20-tenant`
    itself says nothing about a VRF.

### Read: the first Network to match

About 10 minutes. Read `Candidates` and `LinkVRF` in `pkg/derive/vrf.go` and the table of
`TestLinkVRFNarrowed` in `pkg/derive/vrf_test.go`. Then answer before you run anything. A config
has the `Network` documents `05-all` with `Name=eth*` and `20-eth1` with `Name=eth1`, and the
VRF `tenant` names `eth1`. Does the model accept it, and if not, which document does the refusal
name?

Check the answer with a case of your own. Add this line to the table of `TestVRFLinkRefusals`,
run the test, and read the model's answer from the failure:

```go
"a glob before the member": {map[string][]any{"VRF": {vrf("tenant", `{"table": 100, "interfaces": ["eth1"]}`)}, "Network": {net("05-all", `{"match": {"name": "eth*"}}`), link("eth1")}}, "?"},
```

```sh
go test ./pkg/derive -run TestVRFLinkRefusals
```

??? success "The answer"

    ```text
    --- FAIL: TestVRFLinkRefusals (0.00s)
        --- FAIL: TestVRFLinkRefusals/a_glob_before_the_member (0.00s)
            vrf_test.go:181: err = Network/05-all: spec.match.name: Network 05-all's Name=eth* may match links of VRF tenant and links outside it; name its links, want "?"
    ```

    The model refuses, and it names `05-all`, not the VRF. `05-all` sorts before `20-eth1` and
    matches `eth1`, so networkd applies `05-all` to the link and never reads `20-eth1` for it.
    `VRF=tenant` would have to go into `05-all`, which also matches links outside the VRF. Remove
    the line before you go on.

### Change: one word of a message

About 10 minutes. In `pkg/derive/vrf.go`, find the message of the steps above and change its end
from `so give it one` to `so add one`. Predict which Go tests fail, and which other files of the
repository hold the old wording. Then run:

```sh
go test ./pkg/derive
git grep -l 'so give it one' -- modules pkg docs/configure
```

??? success "What holds the message"

    ```text
    --- FAIL: TestVRFLinkRefusals (0.00s)
        --- FAIL: TestVRFLinkRefusals/a_member_no_Network_names (0.00s)
            vrf_test.go:180: err = VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth9, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so add one, want "VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth9, …, so give it one"
        --- FAIL: TestVRFLinkRefusals/a_member_only_a_Network_of_other_keys_matches (0.00s)
            vrf_test.go:180: err = VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth1, which no Network document's [Match] Name= matches without other [Match] keys; VRF= reaches a link through its Network document, so add one, want "VRF/tenant: spec.interfaces[0]: VRF tenant names the interface eth1, …, so give it one"
    FAIL
    ```

    ```text
    docs/configure/vrfs.md
    modules/router/vrf/default.nix
    pkg/derive/vrf_test.go
    ```

    The listing shortens the expected messages. Two cases of the model's own test fail. The
    image test `vrf-unmatched` in `modules/router/vrf/default.nix` would fail in
    `nix flake check`, and the guide's table of refusals quotes the message for operators. A
    change of a message changes all of them in one commit. Undo the change before you go on.

`nix flake check` runs the image tests, the refusal cases among them, next to the Go tests.

## Next

[The firewall](the-firewall.md) is chapter 3. It reads the file that the renderer of
`router-nftables` writes: one table, its chains, the zones and the policies.

To go deeper from here:

- [VRFs on a router](../vrfs.md) explains every case of a link's membership that the model
  resolves or refuses.
- [Extension runtime](https://chalkos.dev/reference/extension-runtime/#program-contract), on the
  site of chalkos, is the contract that a renderer and a check keep.
