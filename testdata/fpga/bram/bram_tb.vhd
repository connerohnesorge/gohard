-- Writes bram.vec, the vectors tools/icesim checks the bitstreams
-- of bram against: 50 runs of 200 cycles, each from power-up with other
-- pseudo-random inputs, and the outputs the simulator shows just before
-- each rising edge. The format is documented in tools/icesim/icebox
-- (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity bram_tb is
  generic (
    RUNS   : positive := 50;
    CYCLES : positive := 200
  );
end entity;

architecture sim of bram_tb is
  -- Each run has a copy of the design, which only it clocks.
  signal clk : std_logic_vector(1 to RUNS) := (others => '0');
  signal we : std_logic;
  signal waddr : std_logic_vector(8 downto 0);
  signal wdata : std_logic_vector(7 downto 0);
  signal re : std_logic;
  signal raddr : std_logic_vector(8 downto 0);
  type rdata_t is array (1 to RUNS) of std_logic_vector(7 downto 0);
  signal rdata : rdata_t;
begin
  copies : for r in 1 to RUNS generate
    dut : entity work.bram
      port map (clk => clk(r),
        we    => we,
        waddr => waddr,
        wdata => wdata,
        re    => re,
        raddr => raddr,
        rdata => rdata(r));
  end generate;

  process
    file vec : text open write_mode is "bram.vec";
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
    header("# Written by bram_tb.vhd; do not edit.");
    header("clock clk");
    header("in we waddr:9 wdata:8 re raddr:9");
    header("out rdata:8");
    for r in 1 to RUNS loop
      header("run");
      lfsr := to_unsigned(r, 16) & x"B00C";
      for n in 0 to CYCLES - 1 loop
        for k in 1 to 29 loop
          lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
            xor lfsr(0));
        end loop;
        we    <= lfsr(0);
        wdata <= std_logic_vector(lfsr(14 downto 7));
        re    <= lfsr(15) or lfsr(16);
        if r mod 2 = 1 then
          -- A few words of the whole memory, so that reads meet writes.
          waddr <= std_logic_vector(lfsr(6 downto 4) & "0000" &
            lfsr(3 downto 2));
          raddr <= std_logic_vector(lfsr(6 downto 4) & "0000" &
            lfsr(18 downto 17));
        else
          -- Writes everywhere, and reads of one word after the other: the
          -- runs together see the initial contents of all.
          waddr <= std_logic_vector(lfsr(27 downto 19));
          raddr <= std_logic_vector(to_unsigned(
            (100 * r + n) mod 512, 9));
        end if;
        wait for 4 ns;
        put((0 => we));
        put(waddr);
        put(wdata);
        put((0 => re));
        put(raddr);
        write(l, string'(" |"));
        put(rdata(r));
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
