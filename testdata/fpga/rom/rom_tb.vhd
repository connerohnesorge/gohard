-- Writes rom.vec, the vectors tools/icesim checks the bitstreams
-- of rom against: pseudo-random inputs and the outputs the simulator
-- shows just before each rising edge. The format is documented in
-- tools/icesim/icebox (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity rom_tb is
end entity;

architecture sim of rom_tb is
  signal clk : std_logic := '0';
  signal we : std_logic;
  signal addr : std_logic_vector(7 downto 0);
  signal din : std_logic_vector(1 downto 0);
  signal dout : std_logic_vector(15 downto 0);
begin
  dut : entity work.rom
    port map (clk => clk,
              we => we,
              addr => addr,
              din => din,
              dout => dout);

  process
    file vec : text open write_mode is "rom.vec";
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
    header("# Written by rom_tb.vhd; do not edit.");
    header("clock clk");
    header("in we addr:8 din:2");
    header("out dout:16");
    for n in 0 to 599 loop
      for k in 1 to 7 loop
        lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
                                     xor lfsr(0));
      end loop;
      -- Read every initial word, then mix writes and reads.
      we   <= lfsr(20) when n > 256 else '0';
      addr <= std_logic_vector(to_unsigned(n, 8)) when n < 256 else
              std_logic_vector(lfsr(7 downto 0) and x"1F");
      din  <= std_logic_vector(lfsr(12 downto 11));
      wait for 4 ns;
      put((0 => we));
      put(addr);
      put(din);
      write(l, string'(" |"));
      put(dout);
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
