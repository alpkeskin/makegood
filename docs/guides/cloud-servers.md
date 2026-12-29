# Let an agent create cloud servers

An agent that creates a server and then fails leaves a machine running that nobody knows about. In this guide a failed task deletes its server again, a lost reply does not create a second one, and an hourly look finds what was left behind anyway. It uses Hetzner Cloud; other providers work the same way with a catalog of their own.

The catalog was written from Hetzner's API description and tested with a stand-in, not with Hetzner itself. Try it in an empty project first.

## 1. Set it up

With makegood [installed](../quickstart.md#1-install):

```sh
makegood init servers
cd servers
curl -fsSLO https://raw.githubusercontent.com/alpkeskin/makegood/main/catalogs/hetzner.yaml
export HCLOUD_TOKEN=...
```

Make a project only for agents and create a token with read and write access in it. Hetzner's tokens cannot be limited further, so the project is the limit. Upload an SSH key there too: the catalog requires one.

In `makegood.yaml`, set `catalog: hetzner.yaml` and add this at the end:

```yaml
sweep:
  every: 1h
```

The catalog allows one type of server, `cpx22`. Add others to `server_type` in `hetzner.yaml`. Then:

```sh
makegood validate
makegood serve
```

## 2. Look before the agent acts

In a second terminal, in the same directory. This creates nothing:

```sh
makegood preview hetzner.server.create \
  --input '{"name":"analytics-1","server_type":"cpx22","image":"ubuntu-24.04","ssh_keys":["ops"],"ref":"ticket-90"}'
```

```text
hetzner.server.create  compensatable
  ...
  approval    not needed
  lost reply  look for it at the service, then ask a person
  undo        hetzner.server.delete
Nothing stands in the way now. Nothing was sent.
```

## 3. Connect the agent

```sh
claude mcp add --transport http makegood http://127.0.0.1:7979/mcp \
  --header "Authorization: Bearer $(cat agent.token)"
```

The agent gets the tool `hetzner_server_create`. It begins a transaction, creates the server, does the rest of its task and commits.

## 4. What happens when something goes wrong

| This happens | makegood does this |
|---|---|
| The reply is lost | Looks for a server with the label `makegood-ref` and this `ref`. If it is there, the work goes on with it |
| A later step fails, or the agent never comes back | Deletes the server, with everything on its disk |
| The name is taken | The operation fails. The server that has the name is not touched |
| Deleting fails | Says so, and a person decides. It is not reported as undone |
| A server has the label, but makegood has no record of it | [Sweep](../concepts.md#sweep) shows it, and a person decides whether it is deleted |

Look up the server by a label, never only by its name, if you write a catalog for another provider. If somebody else already has a server with that name, makegood would take it for its own and delete it when the task fails.
