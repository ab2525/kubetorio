-- Throwaway S10 probe. Loaded only by test/spikes/s10-udp/run.sh.
-- Sends UDP from on_tick or on demand and exposes the receive path so the
-- spike can reproduce the headless crash. Never loaded by the real mod.

local cfg = {
  sending = false,
  port = 34199,
  size = 512,
  per_tick = 1,
  seq = 0,
  sent = 0,
  errors = 0,
  last_err = "",
  stop_at = 0,
}

local function u64(n)
  local t = {}
  for i = 1, 8 do
    t[i] = string.char(n % 256)
    n = math.floor(n / 256)
  end
  return table.concat(t)
end

local function make_payload(seq, size)
  if size <= 8 then
    return u64(seq):sub(1, math.max(size, 0))
  end
  return u64(seq) .. string.rep("x", size - 8)
end

local function send_one()
  cfg.seq = cfg.seq + 1
  local ok, err = pcall(helpers.send_udp, cfg.port, make_payload(cfg.seq, cfg.size))
  if ok then
    cfg.sent = cfg.sent + 1
  else
    cfg.errors = cfg.errors + 1
    cfg.last_err = tostring(err)
  end
end

script.on_event(defines.events.on_tick, function(event)
  if not cfg.sending then
    return
  end
  for _ = 1, cfg.per_tick do
    send_one()
  end
  if cfg.stop_at > 0 and event.tick >= cfg.stop_at then
    cfg.sending = false
  end
end)

local function reply(t)
  rcon.print(helpers.table_to_json(t))
end

commands.add_command("s10-start", "S10: port size per_tick [ticks]", function(event)
  local port, size, per_tick, ticks = (event.parameter or ""):match("^(%d+)%s+(%d+)%s+(%d+)%s*(%d*)$")
  cfg.port = tonumber(port) or 34199
  cfg.size = tonumber(size) or 512
  cfg.per_tick = tonumber(per_tick) or 1
  local duration = tonumber(ticks) or 0
  cfg.stop_at = duration > 0 and (game.tick + duration) or 0
  cfg.sending = true
  reply({ sending = true, port = cfg.port, size = cfg.size, per_tick = cfg.per_tick, stop_at = cfg.stop_at })
end)

commands.add_command("s10-stop", "S10: stop load", function()
  cfg.sending = false
  reply({ sending = false, seq = cfg.seq, sent = cfg.sent, errors = cfg.errors, last_err = cfg.last_err })
end)

commands.add_command("s10-stats", "S10: counters", function()
  reply({
    sending = cfg.sending,
    seq = cfg.seq,
    sent = cfg.sent,
    errors = cfg.errors,
    last_err = cfg.last_err,
    tick = game.tick,
  })
end)

commands.add_command("s10-size", "S10: port size (one datagram)", function(event)
  local port, size = (event.parameter or ""):match("^(%d+)%s+(%d+)$")
  port = tonumber(port) or 34199
  size = tonumber(size) or 512
  cfg.seq = cfg.seq + 1
  local ok, err = pcall(helpers.send_udp, port, make_payload(cfg.seq, size))
  reply({ ok = ok, err = tostring(err), size = size })
end)

commands.add_command("s10-self-send", "S10: send one datagram to our own UDP port", function(event)
  local port = tonumber(event.parameter) or 34198
  cfg.seq = cfg.seq + 1
  local ok, err = pcall(helpers.send_udp, port, make_payload(cfg.seq, 64))
  reply({ ok = ok, err = tostring(err) })
end)

commands.add_command("s10-recv", "S10: call helpers.recv_udp once", function()
  local ok, a, b = pcall(function()
    return helpers.recv_udp()
  end)
  local function desc(v)
    if type(v) == "string" then
      return "string:" .. #v
    end
    return tostring(v)
  end
  reply({ ok = ok, a = desc(a), b = desc(b) })
end)

commands.add_command("s10-available", "S10: is the UDP API present?", function()
  reply({ send_udp = helpers.send_udp ~= nil, recv_udp = helpers.recv_udp ~= nil })
end)

commands.add_command("s10-bench", "S10: port count size (tight send loop)", function(event)
  local port, count, size = (event.parameter or ""):match("^(%d+)%s+(%d+)%s+(%d+)$")
  port = tonumber(port) or 34199
  count = tonumber(count) or 1000
  size = tonumber(size) or 512
  local payload = make_payload(0, size)
  for _ = 1, count do
    helpers.send_udp(port, payload)
  end
  reply({ count = count, size = size, done = true })
end)