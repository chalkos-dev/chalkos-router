# The nightly workflow passes through its schedule or manual dispatch event.
# Attribute names come from the flake. Labels only select from this list.
def pick($group; $attr):
  .[$attr] as $names |
  if ($names | type) != "array" or ($names | length) == 0 then
    error("no checks exported under " + $attr)
  else
    [$names[] as $name |
      select($event != "pull_request" or
        ($labels | index($group) != null or index($group + ":" + $name) != null)) |
      $attr + "." + $name]
  end;

if $event == "pull_request" or $event == "schedule" or $event == "workflow_dispatch" then
  pick("e2e"; "e2e") + pick("vm"; "vmChecks")
else
  error("unexpected router check event: " + $event)
end
