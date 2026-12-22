-- Writes mac.vec, the vectors tools/icesim checks the bitstreams
-- of mac against: pseudo-random inputs and the outputs the simulator
-- shows just before each rising edge. The format is documented in
-- tools/icesim/icebox (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity mac_tb is
end entity;

architecture sim of mac_tb is
  signal clk : std_logic := '0';
  signal a : std_logic_vector(7 downto 0);
  signal b : std_logic_vector(7 downto 0);
  signal q : std_logic_vector(15 downto 0);
begin
  dut : entity work.mac
    port map (clk => clk,
              a => a,
              b => b,
              q => q);

  process
    file vec : text open write_mode is "mac.vec";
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
    header("# Written by mac_tb.vhd; do not edit.");
    header("clock clk");
    header("in a:8 b:8");
    header("out q:16");
    for n in 0 to 399 loop
      for k in 1 to 7 loop
        lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
                                     xor lfsr(0));
      end loop;
      a   <= std_logic_vector(lfsr(7 downto 0));
      b   <= std_logic_vector(lfsr(16 downto 9));
      wait for 4 ns;
      put(a);
      put(b);
      write(l, string'(" |"));
      put(q);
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
