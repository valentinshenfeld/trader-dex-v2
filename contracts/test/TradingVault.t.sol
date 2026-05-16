// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import "forge-std/Test.sol";
import {TradingVault, IERC20} from "../src/TradingVault.sol";
import {IPool, IPoolAddressesProvider, IFlashLoanSimpleReceiver} from "../src/interfaces/IAaveV3.sol";
import {ISwapRouter} from "../src/interfaces/IUniswapV3.sol";

// ══════════════════════════════════════════════════════════════════════
//                         MOCK CONTRACTS
// ══════════════════════════════════════════════════════════════════════

contract MockERC20 is IERC20 {
    string public name;
    string public symbol;
    uint8 public decimals = 18;
    uint256 public override totalSupply;
    mapping(address => uint256) public override balanceOf;
    mapping(address => mapping(address => uint256)) public override allowance;

    constructor(string memory _name, string memory _symbol) {
        name = _name;
        symbol = _symbol;
    }

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
        totalSupply += amount;
    }

    function transfer(address to, uint256 amount) external override returns (bool) {
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
        return true;
    }

    function approve(address spender, uint256 amount) external override returns (bool) {
        allowance[msg.sender][spender] = amount;
        return true;
    }

    function transferFrom(address from, address to, uint256 amount) external override returns (bool) {
        allowance[from][msg.sender] -= amount;
        balanceOf[from] -= amount;
        balanceOf[to] += amount;
        return true;
    }
}

contract MockPool is IPool {
    address public poolAddress;
    TradingVault public vault;
    MockERC20 public token;

    constructor(address _token) {
        token = MockERC20(_token);
    }

    function setVault(address _vault) external {
        vault = TradingVault(payable(_vault));
    }

    function flashLoanSimple(
        address receiverAddress,
        address asset,
        uint256 amount,
        bytes calldata params,
        uint16 /* referralCode */
    ) external override {
        // Transfer flash-borrowed funds to receiver
        MockERC20(asset).transfer(receiverAddress, amount);

        // Call executeOperation on the receiver
        uint256 premium = (amount * 9) / 10_000; // 0.09% fee
        IFlashLoanSimpleReceiver(receiverAddress).executeOperation(
            asset,
            amount,
            premium,
            receiverAddress,
            params
        );

        // Pull back amount + premium
        MockERC20(asset).transferFrom(receiverAddress, address(this), amount + premium);
    }
}

contract MockAddressesProvider is IPoolAddressesProvider {
    address public pool;

    constructor(address _pool) {
        pool = _pool;
    }

    function getPool() external view override returns (address) {
        return pool;
    }
}

contract MockSwapRouter is ISwapRouter {
    // Simple 1:1 swap ratio for testing (minus a small spread)
    uint256 public swapRatio = 9950; // 99.5% ratio

    function setSwapRatio(uint256 _ratio) external {
        swapRatio = _ratio;
    }

    function exactInputSingle(ExactInputSingleParams calldata params)
        external
        payable
        override
        returns (uint256 amountOut)
    {
        MockERC20(params.tokenIn).transferFrom(msg.sender, address(this), params.amountIn);
        amountOut = (params.amountIn * swapRatio) / 10_000;
        require(amountOut >= params.amountOutMinimum, "Slippage exceeded");
        MockERC20(params.tokenOut).transfer(msg.sender, amountOut);
        return amountOut;
    }

    function exactInput(ExactInputParams calldata /* params */)
        external
        payable
        override
        returns (uint256)
    {
        revert("Not implemented in mock");
    }
}

// ══════════════════════════════════════════════════════════════════════
//                         TEST CONTRACT
// ══════════════════════════════════════════════════════════════════════

contract TradingVaultTest is Test {
    TradingVault public vault;
    MockERC20 public tokenA;
    MockERC20 public tokenB;
    MockPool public pool;
    MockAddressesProvider public addressesProvider;
    MockSwapRouter public swapRouter;

    address public owner = address(this);
    address public executor = address(0xBEEF);
    address public unauthorized = address(0xDEAD);

    function setUp() public {
        // Deploy mock tokens
        tokenA = new MockERC20("Token A", "TKA");
        tokenB = new MockERC20("Token B", "TKB");

        // Deploy mock infrastructure
        pool = new MockPool(address(tokenA));
        addressesProvider = new MockAddressesProvider(address(pool));
        swapRouter = new MockSwapRouter();

        // Deploy vault
        vault = new TradingVault(
            address(addressesProvider),
            address(swapRouter),
            50 // 0.5% slippage
        );

        pool.setVault(address(vault));

        // Setup: whitelist tokens and fund mocks
        vault.setWhitelistedToken(address(tokenA), true);
        vault.setWhitelistedToken(address(tokenB), true);
        vault.setAuthorizedExecutor(executor, true);

        // Fund the pool with tokenA for flash loans
        tokenA.mint(address(pool), 1_000_000 ether);

        // Fund the swap router with both tokens for swaps
        tokenA.mint(address(swapRouter), 1_000_000 ether);
        tokenB.mint(address(swapRouter), 1_000_000 ether);
    }

    // ── DEPLOYMENT TESTS ──

    function test_deployment() public view {
        assertEq(vault.owner(), owner);
        assertEq(address(vault.POOL()), address(pool));
        assertEq(address(vault.swapRouter()), address(swapRouter));
        assertEq(vault.maxSlippageBps(), 50);
    }

    function test_revert_zeroAddress_constructor() public {
        vm.expectRevert(TradingVault.ZeroAddress.selector);
        new TradingVault(address(0), address(swapRouter), 50);

        vm.expectRevert(TradingVault.ZeroAddress.selector);
        new TradingVault(address(addressesProvider), address(0), 50);
    }

    function test_revert_invalidSlippage_constructor() public {
        vm.expectRevert(abi.encodeWithSelector(TradingVault.InvalidSlippage.selector, 1001));
        new TradingVault(address(addressesProvider), address(swapRouter), 1001);
    }

    // ── ACCESS CONTROL TESTS ──

    function test_onlyOwner_setWhitelistedToken() public {
        vm.prank(unauthorized);
        vm.expectRevert(TradingVault.Unauthorized.selector);
        vault.setWhitelistedToken(address(tokenA), true);
    }

    function test_onlyOwner_setAuthorizedExecutor() public {
        vm.prank(unauthorized);
        vm.expectRevert(TradingVault.Unauthorized.selector);
        vault.setAuthorizedExecutor(executor, true);
    }

    function test_onlyAuthorized_initiateFlashLoan() public {
        TradingVault.ArbParams memory params = _defaultArbParams();

        vm.prank(unauthorized);
        vm.expectRevert(TradingVault.Unauthorized.selector);
        vault.initiateFlashLoan(address(tokenA), 100 ether, params);
    }

    function test_transferOwnership() public {
        vault.transferOwnership(executor);
        assertEq(vault.owner(), executor);
    }

    function test_revert_transferOwnership_zeroAddress() public {
        vm.expectRevert(TradingVault.ZeroAddress.selector);
        vault.transferOwnership(address(0));
    }

    // ── WHITELIST TESTS ──

    function test_whitelistToken() public {
        address newToken = address(0x1234);
        vault.setWhitelistedToken(newToken, true);
        assertTrue(vault.whitelistedTokens(newToken));

        vault.setWhitelistedToken(newToken, false);
        assertFalse(vault.whitelistedTokens(newToken));
    }

    function test_revert_flashLoan_nonWhitelisted() public {
        address nonWhitelisted = address(0x9999);
        TradingVault.ArbParams memory params = _defaultArbParams();

        vm.expectRevert(abi.encodeWithSelector(TradingVault.TokenNotWhitelisted.selector, nonWhitelisted));
        vault.initiateFlashLoan(nonWhitelisted, 100 ether, params);
    }

    // ── SLIPPAGE TESTS ──

    function test_setMaxSlippage() public {
        vault.setMaxSlippage(100);
        assertEq(vault.maxSlippageBps(), 100);
    }

    function test_revert_invalidSlippage() public {
        vm.expectRevert(abi.encodeWithSelector(TradingVault.InvalidSlippage.selector, 1001));
        vault.setMaxSlippage(1001);
    }

    // ── EMERGENCY TESTS ──

    function test_emergencyWithdraw() public {
        tokenA.mint(address(vault), 100 ether);
        uint256 balBefore = tokenA.balanceOf(owner);

        vault.emergencyWithdraw(address(tokenA), 100 ether);

        assertEq(tokenA.balanceOf(owner), balBefore + 100 ether);
    }

    function test_recoverETH() public {
        vm.deal(address(vault), 1 ether);
        uint256 balBefore = owner.balance;

        vault.recoverETH();

        assertEq(owner.balance, balBefore + 1 ether);
    }

    // ── FLASH LOAN EXECUTION TESTS ──

    function test_flashLoan_profitable() public {
        // Set swap ratio to 100.5% — each leg gains, so round-trip is profitable
        swapRouter.setSwapRatio(10_050);

        // Fund the vault with some tokenA for the premium
        tokenA.mint(address(vault), 10 ether);

        TradingVault.ArbParams memory params = TradingVault.ArbParams({
            tokenA: address(tokenA),
            tokenB: address(tokenB),
            amountIn: 100 ether,
            feeTierLeg1: 3000,
            feeTierLeg2: 3000,
            minProfit: 0 // Accept any profit
        });

        vault.initiateFlashLoan(address(tokenA), 100 ether, params);
    }

    function test_flashLoan_executor() public {
        swapRouter.setSwapRatio(10_050);
        tokenA.mint(address(vault), 10 ether);

        TradingVault.ArbParams memory params = TradingVault.ArbParams({
            tokenA: address(tokenA),
            tokenB: address(tokenB),
            amountIn: 100 ether,
            feeTierLeg1: 3000,
            feeTierLeg2: 3000,
            minProfit: 0
        });

        vm.prank(executor);
        vault.initiateFlashLoan(address(tokenA), 100 ether, params);
    }

    function test_revert_executeOperation_wrongCaller() public {
        bytes memory params = abi.encode(_defaultArbParams());

        vm.prank(unauthorized);
        vm.expectRevert(TradingVault.Unauthorized.selector);
        vault.executeOperation(address(tokenA), 100 ether, 1 ether, address(vault), params);
    }

    // ── HELPER ──

    function _defaultArbParams() internal view returns (TradingVault.ArbParams memory) {
        return TradingVault.ArbParams({
            tokenA: address(tokenA),
            tokenB: address(tokenB),
            amountIn: 100 ether,
            feeTierLeg1: 3000,
            feeTierLeg2: 3000,
            minProfit: 0
        });
    }
}
