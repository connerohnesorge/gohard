library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

-- Four rounds of adding in one clock cycle: far too much for 100 MHz.
entity mixer is
  port (
    clk    : in  std_logic;
    seed   : in  std_logic_vector(15 downto 0);
    digest : out std_logic_vector(15 downto 0));
end entity;

architecture rtl of mixer is
  signal state : unsigned(15 downto 0) := (others => '0');
  signal mixed : unsigned(15 downto 0);
begin
  rounds : process (all)
    variable v : unsigned(15 downto 0);
  begin
    v := state;
    for i in 1 to 4 loop
      v := rotate_left(v, 3) + (v xor unsigned(seed));
    end loop;
    mixed <= v;
  end process;

  hold : process (clk)
  begin
    if rising_edge(clk) then
      state <= mixed;
    end if;
  end process;

  digest <= std_logic_vector(state);
end architecture;
