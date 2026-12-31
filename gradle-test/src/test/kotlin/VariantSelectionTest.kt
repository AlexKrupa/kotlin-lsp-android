import java.io.File
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.gradle.testkit.runner.BuildResult
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

class VariantSelectionTest : FixtureBuildTest() {

    private val outputDir by lazy { File(tempDir, "out") }
    private val oldMark by lazy { File(outputDir, "variant-selection-old") }

    private val appVariants = setOf("demoDebug", "demoQa", "demoRelease", "prodDebug", "prodQa", "prodRelease")

    private fun copyVariantsFixture(): File {
        val projectDir = copyFixture("variants")
        File(projectDir, "build.gradle.kts").appendText(
            """

            gradle.projectsEvaluated {
                subprojects.forEach { project ->
                    println("configured ${'$'}{project.path} ${'$'}{project.tasks.names.filter { it.matches(Regex("pre.*(Debug|Qa|Release|Benchmark)Build")) }}")
                }
            }
            """.trimIndent()
        )
        return projectDir
    }

    private fun readJson(name: String): JsonObject = Json.parseToJsonElement(File(outputDir, name).readText()).jsonObject

    private fun selected(): Map<String, String> =
        readJson("variants.json").getValue("selected").jsonObject.mapValues { it.value.jsonPrimitive.content }

    private fun listed(module: String): Set<String> =
        readJson("variants.json").getValue("modules").jsonObject.getValue(module).jsonArray.map { it.jsonPrimitive.content }.toSet()

    private fun kept(): Map<String, List<String>> =
        readJson("variant-selection.json").getValue("modules").jsonObject
            .mapValues { module -> module.value.jsonObject.getValue("kept").jsonArray.map { it.jsonPrimitive.content } }

    private fun problems(): String = File(outputDir, "problems.json").readText().filterNot { it.isWhitespace() }

    private fun BuildResult.configured(): Map<String, Set<String>> =
        output.lines().filter { it.startsWith("configured :") }.associate { line ->
            val (path, tasks) = line.removePrefix("configured ").split(" ", limit = 2)
            path to tasks.trim('[', ']').split(", ").map { it.removePrefix("pre").removeSuffix("Build").replaceFirstChar(Char::lowercase) }.toSet()
        }

    private val defaultSelection = mapOf(
        ":app" to "prodQa",
        ":e2e" to "demoBenchmark",
        ":feature" to "prodQa",
        ":inner" to "debug",
        ":lib" to "release",
        ":testing" to "release",
        ":unused" to "debug",
        ":withQa" to "qa",
    )

    @Test
    fun selectsDefaultVariantsAndTheVariantsThatTheyNeed() {
        runInitScript(copyVariantsFixture(), outputDir)

        assertEquals(defaultSelection, selected())
        assertEquals(
            defaultSelection.mapValues { listOf(it.value) } + mapOf(":lib" to listOf("release", "debug")),
            kept(),
        )
        assertEquals(appVariants, listed(":app"))
        assertEquals("""{"problems":[]}""", problems())
    }

    @Test
    fun selectsRequestedVariantInEachModuleThatHasIt() {
        val projectDir = copyVariantsFixture()

        runInitScript(projectDir, outputDir, environment = mapOf("LSP_ANDROID_VARIANT" to "demoDebug"))
        assertEquals(
            defaultSelection.mapValues { "debug" } + mapOf(":app" to "demoDebug", ":e2e" to "demoBenchmark", ":feature" to "demoDebug"),
            selected(),
        )

        runInitScript(projectDir, outputDir, environment = mapOf("LSP_ANDROID_VARIANT" to "release"))
        assertEquals(defaultSelection + mapOf(":inner" to "release", ":unused" to "release"), selected())
    }

    @Test
    fun usesDebugAndFirstFlavorsWithNoDefaults() {
        val projectDir = copyVariantsFixture()
        val appBuild = File(projectDir, "app/build.gradle.kts")
        appBuild.writeText(appBuild.readText().replace("isDefault = true", ""))

        runInitScript(projectDir, outputDir)

        assertEquals("demoDebug", selected()[":app"])
        assertEquals("debug", selected()[":lib"])
    }

    @Test
    fun usesTestBuildTypeAndMostDefaultFlavors() {
        val projectDir = copyVariantsFixture()
        val appBuild = File(projectDir, "app/build.gradle.kts")
        appBuild.writeText(appBuild.readText().replaceFirst("isDefault = true", ""))
        appBuild.appendText(
            """

            android {
                testBuildType = "release"
                flavorDimensions += "store"
                productFlavors {
                    create("amazon") { dimension = "store" }
                    create("play") { dimension = "store" }
                }
            }
            """.trimIndent()
        )

        runInitScript(projectDir, outputDir)

        assertEquals("prodAmazonRelease", selected()[":app"])
    }

    @Test
    fun dependencyOnCustomConfigurationKeepsAllVariantsOfOnlyItsModule() {
        val projectDir = copyVariantsFixture()
        File(projectDir, "testing/build.gradle.kts").appendText("\nconfigurations.consumable(\"custom\")\n")
        File(projectDir, "app/build.gradle.kts").appendText(
            "\ndependencies {\n    testImplementation(project(\":testing\", \"custom\"))\n}\n"
        )
        runInitScript(projectDir, outputDir)

        val result = runImport(projectDir, outputDir)

        assertEquals(listOf("release", "debug"), kept()[":testing"])
        assertEquals(setOf("prodQa"), result.configured()[":app"])
        assertEquals(setOf("debug"), result.configured()[":inner"])
        assertEquals(defaultSelection, selected())
        assertEquals("""{"problems":[]}""", problems())
        assertFalse(oldMark.exists(), oldMark.takeIf { it.exists() }?.readText())
    }

    @Test
    fun variantsThatBuildTurnsOnAgainKeepSelectionCurrent() {
        val projectDir = copyVariantsFixture()
        File(projectDir, "app/build.gradle.kts").appendText(
            "\nandroidComponents.finalizeDsl { androidComponents.beforeVariants { it.enable = it.buildType != \"release\" } }\n"
        )
        runInitScript(projectDir, outputDir)

        val result = runImport(projectDir, outputDir)

        assertEquals(setOf("demoDebug", "demoQa", "prodDebug", "prodQa"), result.configured()[":app"])
        assertEquals("prodQa", selected()[":app"])
        assertFalse(oldMark.exists(), oldMark.takeIf { it.exists() }?.readText())
    }

    @Test
    fun importConfiguresOnlyKeptVariants() {
        val projectDir = copyVariantsFixture()
        runInitScript(projectDir, outputDir)
        val selection = File(outputDir, "variant-selection.json").readText()

        val result = runImport(projectDir, outputDir)

        assertEquals(kept().mapValues { it.value.toSet() }, result.configured())
        assertEquals(defaultSelection, selected())
        assertEquals(appVariants, listed(":app"))
        assertTrue("library :lib [release]" in result.output, result.output)
        assertEquals("""{"problems":[]}""", problems())
        assertFalse(oldMark.exists())
        assertEquals(selection, File(outputDir, "variant-selection.json").readText())
    }

    @Test
    fun importConfiguresAllVariantsOfChangedAndNewModules() {
        val projectDir = copyVariantsFixture()
        runInitScript(projectDir, outputDir)
        File(projectDir, "app/build.gradle.kts").appendText(
            "\nandroid.productFlavors.create(\"beta\") { dimension = \"contentType\" }\n"
        )
        File(projectDir, "new").mkdirs()
        File(projectDir, "lib/build.gradle.kts").copyTo(File(projectDir, "new/build.gradle.kts"))
        File(projectDir, "settings.gradle.kts").appendText("\ninclude(\":new\")\n")

        val result = runImport(projectDir, outputDir)

        assertEquals(appVariants + setOf("betaDebug", "betaQa", "betaRelease"), result.configured()[":app"])
        assertEquals(setOf("debug", "release"), result.configured()[":new"])
        assertEquals(setOf("qa"), result.configured()[":withQa"])
        val marked = oldMark.readText()
        assertTrue(":app" in marked && ":new" in marked && ":lib" !in marked, marked)

        runInitScript(projectDir, outputDir)

        assertFalse(oldMark.exists())
        assertEquals("prodQa", selected()[":app"])
        assertTrue("betaQa" in listed(":app"))
    }

    @Test
    fun changeOfRequestedOrDefaultVariantMarksSelection() {
        val projectDir = copyVariantsFixture()
        runInitScript(projectDir, outputDir)

        val requested = runImport(projectDir, outputDir, environment = mapOf("LSP_ANDROID_VARIANT" to "demoDebug"))

        assertEquals(appVariants, requested.configured()[":app"])
        assertEquals("demoDebug", selected()[":app"])
        assertTrue(":app" in oldMark.readText())

        oldMark.delete()
        val appBuild = File(projectDir, "app/build.gradle.kts")
        appBuild.writeText(appBuild.readText().replaceFirst("isDefault = true", ""))

        val changed = runImport(projectDir, outputDir)

        assertEquals(appVariants, changed.configured()[":app"])
        assertEquals("The variants of :app are new or changed", oldMark.readText().trim())
    }

    @Test
    fun importMarksOnlyNewUnresolvedProjectDependency() {
        val projectDir = copyVariantsFixture()
        val withQa = File(projectDir, "withQa/build.gradle.kts")
        // Never resolves: `:e2e` is not a library.
        withQa.appendText("\ndependencies {\n    implementation(project(\":e2e\"))\n}\n")
        runInitScript(projectDir, outputDir)
        assertTrue(":withQa on project ':e2e'" in readJson("variant-selection.json").getValue("unresolved").toString())

        runImport(projectDir, outputDir)
        assertFalse(oldMark.exists())
        // The app needs the release variant, and the selection has only the debug variant.
        File(projectDir, "app/build.gradle.kts").appendText("\ndependencies {\n    implementation(project(\":inner\"))\n}\n")
        runImport(projectDir, outputDir)

        val marked = oldMark.readText()
        assertTrue(":app on project ':inner'" in marked && ":e2e" !in marked, marked)

        runInitScript(projectDir, outputDir)
        runImport(projectDir, outputDir)

        assertEquals("release", selected()[":inner"])
        assertFalse(oldMark.exists())
    }

    @Test
    fun moduleWithNoVariantsKeepsSelectionCurrent() {
        val projectDir = copyVariantsFixture()
        File(projectDir, "unused/build.gradle.kts").appendText("\nandroidComponents.beforeVariants { it.enable = false }\n")
        runInitScript(projectDir, outputDir)

        runImport(projectDir, outputDir)

        assertFalse(oldMark.exists(), oldMark.takeIf { it.exists() }?.readText())
        assertFalse(":unused" in selected())
    }

    @Test
    fun libraryOfIncludedBuildGetsVariantOfApp() {
        val projectDir = copyVariantsFixture()
        copyFixture("variants", File(projectDir, "other"))
        // Two projects with the same group and name are one module for Gradle.
        val otherSettings = File(projectDir, "other/settings.gradle.kts")
        otherSettings.writeText(otherSettings.readText().replace("variants-fixture", "other-fixture"))
        // By its own app, the library of the included build has the debug variant.
        val otherApp = File(projectDir, "other/app/build.gradle.kts")
        otherApp.writeText(otherApp.readText().replace("isDefault = true", ""))
        File(projectDir, "settings.gradle.kts").appendText(
            """

            includeBuild("other") {
                dependencySubstitution { substitute(module("com.other:lib")).using(project(":withQa")) }
            }
            """.trimIndent()
        )
        File(projectDir, "app/build.gradle.kts").appendText("\ndependencies {\n    implementation(\"com.other:lib:1.0\")\n}\n")

        runInitScript(projectDir, outputDir)

        assertEquals(listOf("qa", "debug"), kept()[":other:withQa"])
        assertEquals("qa", selected()[":other:withQa"])

        runImport(projectDir, outputDir)

        assertEquals("qa", selected()[":other:withQa"])
        assertFalse(oldMark.exists(), oldMark.takeIf { it.exists() }?.readText())
    }

    @Test
    fun importConfiguresAllVariantsWithNoResolutionApi() {
        val projectDir = copyVariantsFixture()
        val script = File(tempDir, "changed.gradle")
        script.writeText(initScript.readText().replace("owner.applyToMutableState", "owner.removedApi"))
        runInitScript(projectDir, outputDir, script = script)

        val result = runImport(projectDir, outputDir)

        assertEquals("prodQa", selected()[":app"])
        assertEquals(appVariants, result.configured()[":app"])
        assertEquals(setOf("debug", "release"), result.configured()[":lib"])
        assertTrue("ProjectState.applyToMutableState" in problems(), problems())
        assertFalse(oldMark.exists())
    }

    @Test
    fun allVariantsKeepsOldRule() {
        val projectDir = copyVariantsFixture()
        val environment = mapOf("KOTLIN_LSP_ANDROID_ALL_VARIANTS" to "true")
        runInitScript(projectDir, outputDir, environment = environment)

        assertEquals("demoQa", selected()[":app"])
        assertEquals("debug", selected()[":lib"])
        assertEquals("true", readJson("variant-selection.json").getValue("allVariants").jsonPrimitive.content)

        val result = runImport(projectDir, outputDir, environment = environment)

        assertEquals(appVariants, result.configured()[":app"])
        assertEquals("demoQa", selected()[":app"])
        assertFalse(oldMark.exists())
    }

    @Test
    fun importWithNoSelectionConfiguresAllVariants() {
        val projectDir = copyVariantsFixture()

        val result = runImport(projectDir, outputDir)

        assertEquals(appVariants, result.configured()[":app"])
        assertTrue(oldMark.isFile)
    }
}
