library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

-- One lane: a shift register with feedback feeds a multiplier whose
-- products are added up. The multiplier is written as its additions, so
-- that it is made of LUTs on every part.
entity lane is
  generic (SEED : natural);
  port (
    clk : in  std_logic;
    rst : in  std_logic;
    d   : in  std_logic;
    sum : out unsigned(19 downto 0));
end entity;

architecture rtl of lane is
  signal lfsr    : unsigned(15 downto 0) := to_unsigned(SEED, 16);
  signal product : unsigned(15 downto 0) := (others => '0');
  signal acc     : unsigned(19 downto 0) := (others => '0');

  function times(a, b : unsigned(7 downto 0)) return unsigned is
    variable p : unsigned(15 downto 0) := (others => '0');
  begin
    for i in b'range loop
      p := p(14 downto 0) & '0';
      if b(i) = '1' then
        p := p + a;
      end if;
    end loop;
    return p;
  end function;
begin
  step : process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        lfsr <= to_unsigned(SEED, 16);
      else
        lfsr <= lfsr(14 downto 0) &
          (lfsr(15) xor lfsr(13) xor lfsr(12) xor lfsr(10) xor d);
      end if;
    end if;
  end process;

  mac : process (clk)
  begin
    if rising_edge(clk) then
      product <= times(lfsr(7 downto 0), lfsr(15 downto 8));
      if rst = '1' then
        acc <= (others => '0');
      else
        acc <= acc + product;
      end if;
    end if;
  end process;

  sum <= acc;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

-- With 27 lanes more than half of an HX8K, with 64 of an LFE5U-25F, for
-- the incremental runs of gohard impl (#89).
entity lanes is
  generic (N : positive := 27);
  port (
    clk : in  std_logic;
    rst : in  std_logic;
    d   : in  std_logic;
    q   : out std_logic_vector(7 downto 0);
    led : out std_logic);
end entity;

architecture rtl of lanes is
  type sums_t is array (0 to N - 1) of unsigned(19 downto 0);
  signal sums  : sums_t;
  signal mixed : unsigned(19 downto 0) := (others => '0');
  signal pick  : unsigned(5 downto 0)  := (others => '0');
  signal count : unsigned(9 downto 0)  := (others => '0');
begin
  lanes_g : for i in 0 to N - 1 generate
    u_lane : entity work.lane
      generic map (SEED => 1 + 2677 * i)
      port map (clk => clk, rst => rst, d => d, sum => sums(i));
  end generate;

  gather : process (clk)
  begin
    if rising_edge(clk) then
      if pick = N - 1 then
        pick <= (others => '0');
      else
        pick <= pick + 1;
      end if;
      mixed <= rotate_left(mixed, 1) xor sums(to_integer(pick));
      count <= count + 1;
    end if;
  end process;

  q   <= std_logic_vector(mixed(19 downto 12) xor mixed(7 downto 0));
  led <= count(count'high);
end architecture;
