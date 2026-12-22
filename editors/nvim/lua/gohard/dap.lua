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

-- The cursor to send next, the id of the client that runs a command,
-- and whether the session set a cursor.
local cursor = { next = nil, busy = nil, moved = false }

-- move sends the language server its gohard.setWaveformCursor with arg.
-- One command runs at a time, and of the stops that come meanwhile only
-- the last one counts, so a held step key queues nothing. Errors are
-- dropped: the debugger works without a waveform.
local function move(arg)
  cursor.next = nil
  local client = vim.lsp.get_clients({ name = 'gohard' })[1]
  if not client then
    return
  end
  if cursor.busy == client.id then
    cursor.next = arg
    return
  end
  cursor.busy = client.id
  local sent = compat.request(client, 'workspace/executeCommand', {
    command = 'gohard.setWaveformCursor',
    arguments = { arg },
  }, function()
    cursor.busy = nil
    if cursor.next then
      move(cursor.next)
    end
  end)
  if not sent then
    cursor.busy = nil
  end
end

local function follow(dap)
  dap.listeners.after.event_stopped['gohard'] = function(session, body)
    if session.config.type == 'gohard' and body and body.gohardCursor then
      cursor.moved = true
      move(body.gohardCursor)
    end
  end
  local function finish(session)
    if session.config.type == 'gohard' and cursor.moved then
      cursor.moved = false
      move(vim.empty_dict())
    end
  end
  dap.listeners.after.event_terminated['gohard'] = finish
  dap.listeners.after.disconnect['gohard'] = finish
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
  if o.waveform_cursor then
    follow(dap)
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
