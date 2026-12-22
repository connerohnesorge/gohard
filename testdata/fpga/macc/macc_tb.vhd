-- Writes macc.vec, the vectors tools/icesim checks the bitstreams
-- of macc against: 50 runs of 200 cycles, each from power-up with other
-- pseudo-random inputs, and the outputs the simulator shows just before
-- each rising edge. The format is documented in tools/icesim/icebox
-- (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity macc_tb is
  generic (
    RUNS   : positive := 50;
    CYCLES : positive := 200
  );
end entity;

architecture sim of macc_tb is
  -- Each run has a copy of the design, which only it clocks.
  signal clk : std_logic_vector(1 to RUNS) := (others => '0');
  signal clear : std_logic;
  signal en : std_logic;
  signal a : std_logic_vector(7 downto 0);
  signal b : std_logic_vector(7 downto 0);
  type acc_t is array (1 to RUNS) of std_logic_vector(17 downto 0);
  signal acc : acc_t;
begin
  copies : for r in 1 to RUNS generate
    dut : entity work.macc
      port map (clk => clk(r),
        clear => clear,
        en    => en,
        a     => a,
        b     => b,
        acc   => acc(r));
  end generate;

  process
    file vec : text open write_mode is "macc.vec";
    variable l : line;
    variable lfsr : unsigned(31 downto 0);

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
          when '0' => write(l, character'('0'));
          when '1' => write(l, character'('1'));
          when others => write(l, character'('-'));
        end case;
      end loop;
    end procedure;
  begin
    header("# Written by macc_tb.vhd; do not edit.");
    header("clock clk");
    header("in clear en a:8 b:8");
    header("out acc:18");
    for r in 1 to RUNS loop
      header("run");
      lfsr := to_unsigned(r, 16) & x"B00C";
      for n in 0 to CYCLES - 1 loop
        for k in 1 to 29 loop
          lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
            xor lfsr(0));
        end loop;
        clear <= '1' when n = 0 or lfsr(27 downto 22) = 0 else '0';
        en    <= lfsr(20) or lfsr(21);
        a     <= std_logic_vector(lfsr(7 downto 0));
        b     <= std_logic_vector(lfsr(17 downto 10));
        wait for 4 ns;
        put((0 => clear));
        put((0 => en));
        put(a);
        put(b);
        write(l, string'(" |"));
        put(acc(r));
        writeline(vec, l);
        clk(r) <= '1';
        wait for 5 ns;
        clk(r) <= '0';
        wait for 1 ns;
      end loop;
    end loop;
    file_close(vec);
    wait;
  end process;
end architecture;
