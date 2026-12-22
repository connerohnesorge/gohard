-- Writes tally.vec, the vectors tools/icesim checks the bitstreams
-- of tally against: pseudo-random inputs and the outputs the simulator
-- shows just before each rising edge. The format is documented in
-- tools/icesim/icebox (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity tally_tb is
end entity;

architecture sim of tally_tb is
  signal clk : std_logic := '0';
  signal rst : std_logic;
  signal hit : std_logic_vector(2 downto 0);
  signal total : std_logic_vector(5 downto 0);
  signal ready : std_logic;
  signal parity : std_logic;
begin
  dut : entity work.tally
    port map (clk => clk,
              rst => rst,
              hit => hit,
              total => total,
              ready => ready,
              parity => parity);

  process
    file vec : text open write_mode is "tally.vec";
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
    header("# Written by tally_tb.vhd; do not edit.");
    header("clock clk");
    header("in rst hit:3");
    header("out total:6 ready parity");
    for n in 0 to 299 loop
      for k in 1 to 7 loop
        lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
                                     xor lfsr(0));
      end loop;
      -- A run without a reset long enough to reach the done state.
      rst <= '1' when n < 2 or (n > 150 and lfsr(12 downto 8) = 0)
             else '0';
      hit <= std_logic_vector(lfsr(2 downto 0));
      wait for 4 ns;
      put((0 => rst));
      put(hit);
      write(l, string'(" |"));
      put(total);
      put((0 => ready));
      put((0 => parity));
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
