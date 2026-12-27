package com.jetbrains.ls.imports.gradle;

import com.jetbrains.ls.imports.gradle.model.builder.android.AndroidVariants;
import java.util.List;
import org.gradle.api.Plugin;
import org.gradle.api.invocation.Gradle;

/** A fake of the import plugin of kotlin-lsp. The init script finds the plugin and its classes by name. */
public class IdeaGradleLspPlugin implements Plugin<Gradle> {
    @Override
    public void apply(Gradle gradle) {
        gradle.allprojects(project -> {
            for (String pluginId : List.of("com.android.application", "com.android.library")) {
                project.getPluginManager().withPlugin(pluginId, plugin -> AndroidVariants.access$collectAndroidVariants(project));
            }
            project.afterEvaluate(evaluated -> evaluated.getTasks().register("prepareKotlinIdeaImport"));
        });
    }
}
