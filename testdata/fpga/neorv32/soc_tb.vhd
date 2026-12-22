-- Writes soc.vec, the vectors tools/icesim checks the bitstream of the
-- system against, one row for each clock: the program of boot.S from
-- reset to its prompt, pseudo-random inputs, and three characters to
-- UART0, which the program answers. The format is documented in
-- tools/icesim/icebox (Vectors).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use std.textio.all;

entity soc_tb is
  generic (CYCLES : positive := 20_000);
end entity;

architecture sim of soc_tb is
  constant BIT_CLOCKS : positive := 12; -- 1 MBd at 12 MHz
  constant FIRST_CHAR : positive := 17_000;

  -- "GH!" as sent: idle, then each time a start bit, the character from
  -- bit 0 on and two stop bits.
  constant FRAMES : std_logic_vector(0 to 32) :=
    "0" & "11100010" & "11" &
    "0" & "00010010" & "11" &
    "0" & "10000100" & "11";

  signal clk      : std_logic := '0';
  signal rstn     : std_logic;
  signal gpio_in  : std_logic_vector(3 downto 0);
  signal gpio_out : std_logic_vector(3 downto 0);
  signal uart_rx  : std_logic;
  signal uart_tx  : std_logic;
begin
  dut : entity work.soc
    port map (clk => clk,
              rstn => rstn,
              gpio_in => gpio_in,
              gpio_out => gpio_out,
              uart_rx => uart_rx,
              uart_tx => uart_tx);

  process
    file vec : text open write_mode is "soc.vec";
    variable l    : line;
    variable lfsr : unsigned(31 downto 0) := x"1ACE_B00C";
    variable at   : natural;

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
    header("# Written by soc_tb.vhd; do not edit.");
    header("clock clk");
    header("in rstn uart_rx gpio_in:4");
    header("out uart_tx gpio_out:4");
    for n in 0 to CYCLES - 1 loop
      -- New inputs every 64 clocks.
      if n mod 64 = 0 then
        for k in 1 to 7 loop
          lfsr := lfsr(30 downto 0) & (lfsr(31) xor lfsr(21) xor lfsr(1)
                                       xor lfsr(0));
        end loop;
      end if;
      rstn    <= '1' when n >= 8 else '0';
      gpio_in <= std_logic_vector(lfsr(3 downto 0));
      uart_rx <= '1';
      if n >= FIRST_CHAR then
        at := (n - FIRST_CHAR) / BIT_CLOCKS;
        if at <= FRAMES'right then
          uart_rx <= FRAMES(at);
        end if;
      end if;
      wait for 40 ns;
      put((0 => rstn));
      put((0 => uart_rx));
      put(gpio_in);
      write(l, string'(" |"));
      put((0 => uart_tx));
      put(gpio_out);
      writeline(vec, l);
      clk <= '1';
      wait for 40 ns;
      clk <= '0';
      wait for 3 ns;
    end loop;
    file_close(vec);
    wait;
  end process;
end architecture;
