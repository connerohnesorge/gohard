-- GoHard simulation debugger for nvim-dap (#68, #74): registers the
-- `gohard` adapter, which runs `gohard dap` over stdio, and launch
-- configurations for VHDL buffers. nvim-dap
-- (https://github.com/mfussenegger/nvim-dap) must be installed; this
-- module only configures it.
--
-- Usage:
--   require('gohard.dap').setup()
--   require('gohard.dap').setup({ testbench = 'tb_top', seed = 3 })
--
-- Then :DapToggleBreakpoint on a statement and :DapContinue. Stepping
-- back (:lua require('dap').step_back()) and reverse continue work
-- too. :GoHardDebug sends the debugger's own commands, which nvim-dap's
-- REPL takes as well:
--   :GoHardDebug watch q = '1'   a data breakpoint on the signal q
--   :GoHardDebug why q           what set q, and when
--   :GoHardDebug help            the rest
-- Each stop moves the waveform cursor of the language server, which
-- drives the values in hovers and inlay hints and Surfer's cursor
-- (#76), when the server has a run of the testbench at the same seed.
-- The adapter analyzes the project of the configuration's cwd
-- (the folder Neovim was started in by default), like `gohard check`.

local compat = require('gohard.compat')

local M = {}

---@class gohard.DapOptions
---@field cmd? string[]          adapter command (default gohard dap)
---@field testbench? string      testbench to run; asked for when nil
---@field seed? integer          simulation seed (default 0)
---@field stopOnEntry? boolean   stop at the first statement (false)
---@field stopAtEnd? boolean     stop at the end of the run (false)
---@field granularity? string    what a step goes by: statement (the
---default), process, delta or time
---@field waveform_cursor? boolean  a stop moves the waveform cursor (true)

M.defaults = {
  cmd = { 'gohard', 'dap' },
  testbench = nil,
  seed = 0,
  stopOnEntry = false,
  stopAtEnd = false,
  granularity = 'statement',
  waveform_cursor = true,
}

--- The debugger's commands, for completion; the adapter's `help`
--- describes them.
M.commands = {
  'help', 'why', 'cone', 'watch', 'unwatch', 'granularity', 'step',
  'back', 'goto', 'at', 'start', 'end', 'fork',
}

--- command runs a command of the debugger (or shows a signal or
--- variable) in the current frame and passes its answer to fn, which
--- by default shows it in a notification.
---@param text string
---@param fn? fun(answer?: string, err?: string)
function M.command(text, fn)
  fn = fn or function(answer, err)
    vim.notify(err or answer or '',
      err and vim.log.levels.ERROR or vim.log.levels.INFO)
  end
  local ok, dap = pcall(require, 'dap')
  local session = ok and dap.session() or nil
  if not session or session.config.type ~= 'gohard' then
    fn(nil, 'gohard.dap: no GoHard debug session')
    return
  end
  local frame = session.current_frame
  session:request('evaluate', {
    expression = text,
    context = 'repl',
    frameId = frame and frame.id or nil,
  }, function(err, resp)
    if err then
      fn(nil, err.message or tostring(err))
    else
      fn(resp.result)
    end
  end)
end

-- By the id of a language client: its cursor to send next, whether it
-- runs a command, and the debug session that set its cursor last.
---@type table<integer, { next?: table, busy?: boolean, owner?: table }>
local cursors = {}

-- server is the language client of the project session debugs, the one
-- with the innermost root around its folder, or else the only one.
local function server(session)
  local clients = vim.lsp.get_clients({ name = 'gohard' })
  local dir = vim.fs.normalize(session.config.cwd or vim.fn.getcwd())
  local best, len = nil, -1
  for _, c in ipairs(clients) do
    local root = c.root_dir and vim.fs.normalize(c.root_dir)
    if root and #root > len and
        vim.startswith(dir .. '/', (root:gsub('/*$', '/'))) then
      best, len = c, #root
    end
  end
  return best or #clients == 1 and clients[1] or nil
end

-- move sends the client gohard.setWaveformCursor with arg. One command
-- runs at a time, and of the stops that come meanwhile only the last
-- one counts, so a held step key queues nothing. Errors are dropped:
-- the debugger works without a waveform.
local function move(client, arg)
  local cursor = cursors[client.id]
  if cursor.busy then
    cursor.next = arg
    return
  end
  cursor.next, cursor.busy = nil, true
  local sent = compat.request(client, 'workspace/executeCommand', {
    command = 'gohard.setWaveformCursor',
    arguments = { arg },
  }, function()
    cursor.busy = false
    if cursor.next then
      move(client, cursor.next)
    end
  end)
  if not sent then
    cursor.busy = false
  end
end

-- follow makes the stops move the cursor, or, when on is false, undoes
-- that. The end of a session removes the cursor if it was the last to
-- set it.
local function follow(dap, on)
  local function stopped(session, body)
    if session.config.type ~= 'gohard' or not body or
        not body.gohardCursor then
      return
    end
    local client = server(session)
    if client then
      cursors[client.id] = cursors[client.id] or {}
      cursors[client.id].owner = session
      move(client, body.gohardCursor)
    end
  end
  local function finish(session)
    for id, cursor in pairs(cursors) do
      local client = vim.lsp.get_client_by_id(id)
      if not client then
        cursors[id] = nil
      elseif cursor.owner == session then
        cursor.owner = nil
        move(client, vim.empty_dict())
      end
    end
  end
  local after = dap.listeners.after
  after.event_stopped['gohard'] = on and stopped or nil
  after.event_terminated['gohard'] = on and finish or nil
  after.disconnect['gohard'] = on and finish or nil
end

---@param opts? gohard.DapOptions
function M.setup(opts)
  local ok, dap = pcall(require, 'dap')
  if not ok then
    vim.notify('gohard.dap: nvim-dap is not installed', vim.log.levels.WARN)
    return
  end
  local o = vim.tbl_deep_extend('force', M.defaults, opts or {})
  dap.adapters.gohard = function(callback, config)
    callback({
      type = 'executable',
      command = o.cmd[1],
      args = vim.list_slice(o.cmd, 2),
      options = {
        cwd = config.cwd or vim.fn.getcwd(),
        -- A frame in a bundled std/ieee file has no path; nvim-dap
        -- reads its text from the adapter (a source request).
        source_filetype = 'vhdl',
      },
    })
  end
  follow(dap, o.waveform_cursor)
  -- The lens "Debug this run" of a property: the server answers with the
  -- configuration to start.
  vim.lsp.commands['gohard.debugCounterexample'] = function(cmd, ctx)
    local client = vim.lsp.get_client_by_id(ctx.client_id)
    if not client then
      return
    end
    compat.request(client, 'workspace/executeCommand', {
      command = cmd.command,
      arguments = cmd.arguments,
    }, function(err, result)
      if err then
        vim.notify('gohard: ' .. (err.message or tostring(err)),
          vim.log.levels.ERROR)
      elseif type(result) == 'table' then
        dap.run(vim.tbl_extend('keep', result,
          { granularity = o.granularity }))
      end
    end)
  end
  local testbench = o.testbench
  if testbench == nil then
    testbench = function()
      -- Empty: the project's only testbench.
      return vim.fn.input('Testbench: ')
    end
  end
  dap.configurations.vhdl = dap.configurations.vhdl or {}
  table.insert(dap.configurations.vhdl, {
    type = 'gohard',
    request = 'launch',
    name = 'GoHard: debug testbench',
    cwd = '${workspaceFolder}',
    testbench = testbench,
    seed = o.seed,
    stopOnEntry = o.stopOnEntry,
    stopAtEnd = o.stopAtEnd,
    granularity = o.granularity,
  })
  table.insert(dap.configurations.vhdl, {
    type = 'gohard',
    request = 'launch',
    name = 'GoHard: open a finished trace',
    cwd = '${workspaceFolder}',
    trace = function()
      return vim.fn.input('Trace: ', '.gohard/traces/', 'file')
    end,
    granularity = o.granularity,
  })
  vim.api.nvim_create_user_command('GoHardDebug', function(a)
    M.command(a.args)
  end, {
    nargs = '+',
    desc = 'A command of the GoHard debugger (help lists them)',
    complete = function(lead, line)
      if line:match('^%s*%S+%s+%S*$') == nil then
        return {}
      end
      return vim.tbl_filter(function(c)
        return vim.startswith(c, lead)
      end, M.commands)
    end,
  })
end

return M
