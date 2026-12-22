-- Writes lanes.vec, the vectors tools/icesim checks the bitstreams
-- of lanes against: pseudo-random inputs and the outputs the simulator
-- shows just before each rising edge. The format is documented in
-- tools/icesim/icebox (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity lanes_tb is
end entity;

architecture sim of lanes_tb is
  signal clk : std_logic := '0';
  signal rst : std_logic;
  signal d   : std_logic;
  signal q   : std_logic_vector(7 downto 0);
  signal led : std_logic;
begin
  dut : entity work.lanes
    port map (clk => clk, rst => rst, d => d, q => q, led => led);

  process
    file vec : text open write_mode is "lanes.vec";
    variable l    : line;
    variable lfsr : unsigned(31 downto 0) := x"1ACE_B00C";

    procedure header(s : string) is
    begin
      write(l, s);
      writeline(vec, l);
    end procedure;

    procedure put(v : std_logic_vector) is
    begin
      write(l, character'(' '));
      for i in v'range loop
        case v(i) is
          when '0'    => write(l, character'('0'));
          when '1'    => write(l, character'('1'));
          when others => write(l, character'('-'));
        end case;
      end loop;
    end procedure;
  begin
    header("# Written by lanes_tb.vhd; do not edit.");
    header("clock clk");
    header("in rst d");
    header("out q:8 led");
    for n in 0 to 5099 loop
      for k in 1 to 7 loop
        lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
                                     xor lfsr(0));
      end loop;
      rst <= '1' when n < 2 or lfsr(20 downto 12) = 0 else '0';
      d   <= lfsr(3);
      wait for 4 ns;
      put((0 => rst));
      put((0 => d));
      write(l, string'(" |"));
      put(q);
      put((0 => led));
      writeline(vec, l);
      clk <= '1';
      wait for 5 ns;
      clk <= '0';
      wait for 1 ns;
    end loop;
    file_close(vec);
    wait;
  end process;
end architecture;
