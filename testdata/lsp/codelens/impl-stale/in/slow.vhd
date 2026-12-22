library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

-- A design that misses its timing on purpose: the path from the shift
-- register of the inputs through mixer to its state (#87).
entity slow is
  port (
    clk : in  std_logic;
    d   : in  std_logic;
    q   : out std_logic);
end entity;

architecture rtl of slow is
  signal taps   : std_logic_vector(15 downto 0) := (others => '0');
  signal digest : std_logic_vector(15 downto 0);
begin
  shift : process (clk)
  begin
    if rising_edge(clk) then
      taps <= taps(14 downto 0) & d;
    end if;
  end process;

  u_mixer : entity work.mixer
    port map (clk => clk, seed => taps, digest => digest);

  answer : process (clk)
    variable sum : unsigned(15 downto 0) := (others => '0');
  begin
    if rising_edge(clk) then
      q   <= sum(15) xor sum(0);
      sum := sum + unsigned(digest);
    end if;
  end process;
end architecture;
-- edited
