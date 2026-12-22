-- Writes blinky_fsm.vec, the vectors tools/icesim checks the bitstreams
-- of blinky_fsm against: 50 runs of 200 cycles, each from power-up with other
-- pseudo-random inputs, and the outputs the simulator shows just before
-- each rising edge. The format is documented in tools/icesim/icebox
-- (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity blinky_fsm_tb is
  generic (
    RUNS   : positive := 50;
    CYCLES : positive := 200
  );
end entity;

architecture sim of blinky_fsm_tb is
  -- Each run has a copy of the design, which only it clocks.
  signal clk : std_logic_vector(1 to RUNS) := (others => '0');
  signal rst : std_logic;
  signal go : std_logic;
  type led_t is array (1 to RUNS) of std_logic_vector(1 downto 0);
  signal led : led_t;
begin
  copies : for r in 1 to RUNS generate
    dut : entity work.blinky_fsm
      port map (clk => clk(r),
        rst => rst,
        go  => go,
        led => led(r));
  end generate;

  process
    file vec : text open write_mode is "blinky_fsm.vec";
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
    header("# Written by blinky_fsm_tb.vhd; do not edit.");
    header("clock clk");
    header("in rst go");
    header("out led:2");
    for r in 1 to RUNS loop
      header("run");
      lfsr := to_unsigned(r, 16) & x"B00C";
      for n in 0 to CYCLES - 1 loop
        for k in 1 to 29 loop
          lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
            xor lfsr(0));
        end loop;
        rst <= '1' when n < 2 or lfsr(27 downto 23) = 0 else '0';
        go  <= lfsr(3);
        wait for 4 ns;
        put((0 => rst));
        put((0 => go));
        write(l, string'(" |"));
        put(led(r));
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
