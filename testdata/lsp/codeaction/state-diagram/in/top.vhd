-- State machines in one and in two processes, and nested records.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rstn : in  std_ulogic;
    rx        : in  std_ulogic;
    ready     : in  std_ulogic;
    data      : out std_ulogic_vector(7 downto 0);
    valid     : out std_ulogic;
    busy      : out std_ulogic;
    code      : out std_ulogic_vector(1 downto 0)
  );
end entity;

architecture rtl of top is
  type state_t is (idle, start, bits, stop);
  type count_t is record
    baud : unsigned(1 downto 0);
    nbit : natural range 0 to 7;
  end record;
  type ctrl_t is record
    state : state_t;
    cnt   : count_t;
    sreg  : std_ulogic_vector(7 downto 0);
    valid : std_ulogic;
  end record;
  constant ctrl_reset : ctrl_t := (idle, ("00", 0), (others => '0'), '0');
  signal ctrl, ctrl_nxt : ctrl_t;
  type hs_t is (empty, full, drain);
  signal hs : hs_t;
begin
  process (clk, rstn)
  begin
    if rstn = '0' then
      ctrl <= ctrl_reset;
    elsif rising_edge(clk) then
      ctrl <= ctrl_nxt;
    end if;
  end process;

  process (all)
  begin
    ctrl_nxt <= ctrl;
    ctrl_nxt.valid <= '0';
    case ctrl.state is
      when idle =>
        ctrl_nxt.cnt <= ("01", 0);
        if rx = '0' then
          ctrl_nxt.state <= start;
        end if;
      when start =>
        ctrl_nxt.cnt.baud <= ctrl.cnt.baud - 1;
        if ctrl.cnt.baud = 0 then
          ctrl_nxt.state <= bits;
        end if;
      when bits =>
        ctrl_nxt.sreg <= rx & ctrl.sreg(7 downto 1);
        if ctrl.cnt.nbit = 7 then
          ctrl_nxt.state <= stop;
        else
          ctrl_nxt.cnt.nbit <= ctrl.cnt.nbit + 1;
        end if;
      when stop =>
        ctrl_nxt.valid <= rx;
        ctrl_nxt.state <= idle;
    end case;
  end process;
  data  <= ctrl.sreg;
  valid <= ctrl.valid;
  busy  <= '0' when ctrl.state = idle else '1';

  process (clk)
  begin
    if rising_edge(clk) then
      if rstn = '0' then
        hs   <= empty;
        code <= "00";
      else
        case hs is
          when empty =>
            code <= "01";
            if ctrl.valid = '1' then
              hs <= full;
            end if;
          when full =>
            code <= "10";
            if ready = '1' then
              hs <= drain;
            end if;
          when others =>
            code <= "11";
            hs <= empty;
        end case;
      end if;
    end if;
  end process;
end architecture;
